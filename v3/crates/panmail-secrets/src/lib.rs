//! The encrypted values panmail v2 stores, read and written the same way.
//!
//! * [`Keyring`]: credentials stored in the database (provider passwords,
//!   API secrets). `enc:v2:<key id>:<base64>` names the key it was written
//!   with; `enc:v1:<base64>` is the older form without one. Both are AES-GCM,
//!   the 12-byte nonce first, in unpadded standard base64. The key id is the
//!   first four bytes of the key's SHA-256, in hex.
//! * [`config_password`]: the database password in `db_config.yaml`, written
//!   as `enc:<base64>` under the config file's `auth.symmetric_key`. Same
//!   layout, padded base64.
//!
//! The tests read values v2 wrote (`v3/fixtures`), so a difference in any
//! detail above fails them.
#![forbid(unsafe_code)]

use std::fmt;

use aws_lc_rs::aead::{AES_128_GCM, AES_256_GCM, Aad, LessSafeKey, NONCE_LEN, Nonce, UnboundKey};
use aws_lc_rs::digest::{SHA256, digest};
use base64::Engine;
use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD};

/// The environment variable that holds the data key, as in v2.
pub const ENV_KEY_NAME: &str = "PANMAIL_SECRET_KEY";
/// The environment variable that holds decrypt-only keys, comma-separated.
pub const ENV_RETIRED_KEYS_NAME: &str = "PANMAIL_SECRET_KEYS_RETIRED";

const PREFIX_V1: &str = "enc:v1:";
const PREFIX_V2: &str = "enc:v2:";
const TAG_LEN: usize = 16;

/// Why a value could not be encrypted or decrypted.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Error {
    /// A key that is not 64 hex characters.
    InvalidKey,
    /// An encrypted value and no key to read it with.
    NoKey,
    /// `enc:v2:` without the key id after it.
    MissingKeyId,
    /// A value that starts like an encrypted one but is not valid base64.
    InvalidBase64,
    /// Shorter than a nonce.
    TooShort,
    /// Written with a key id that no configured key has.
    UnknownKey(String),
    /// No configured key opens it, or it was altered.
    Undecryptable,
    /// The decrypted bytes are not UTF-8. v2 only ever encrypts strings.
    NotUtf8,
    /// The system's random source failed.
    Random,
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::InvalidKey => f.write_str("encryption key must be 64 hex characters (32 bytes)"),
            Error::NoKey => f.write_str("no encryption key configured"),
            Error::MissingKeyId => f.write_str("stored secret is missing its key identifier"),
            Error::InvalidBase64 => f.write_str("stored secret is not valid base64"),
            Error::TooShort => f.write_str("stored secret is too short to be valid"),
            Error::UnknownKey(id) => write!(
                f,
                "stored secret was written with key {id}, which is not configured; \
                 add it to {ENV_RETIRED_KEYS_NAME} to read it"
            ),
            Error::Undecryptable => f.write_str("stored secret could not be decrypted with any configured key"),
            Error::NotUtf8 => f.write_str("stored secret is not text"),
            Error::Random => f.write_str("the system's random source failed"),
        }
    }
}

impl std::error::Error for Error {}

struct Entry {
    id: String,
    key: LessSafeKey,
}

impl Entry {
    fn new(key_hex: &str) -> Result<Entry, Error> {
        let raw = decode_hex(key_hex.trim()).ok_or(Error::InvalidKey)?;
        if raw.len() != 32 {
            return Err(Error::InvalidKey);
        }
        let key = UnboundKey::new(&AES_256_GCM, &raw).map_err(|_| Error::InvalidKey)?;
        Ok(Entry {
            id: key_id(&raw),
            key: LessSafeKey::new(key),
        })
    }
}

/// The keys stored credentials are encrypted with: one primary key that
/// writes, and retired keys that only read, as during a key change.
pub struct Keyring {
    primary: Entry,
    retired: Vec<Entry>,
}

impl fmt::Debug for Keyring {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // Key ids only: they name a key without giving anything of it away.
        f.debug_struct("Keyring")
            .field("primary", &self.primary.id)
            .field(
                "retired",
                &self.retired.iter().map(|e| e.id.as_str()).collect::<Vec<_>>(),
            )
            .finish()
    }
}

impl Keyring {
    /// A keyring with `primary_hex` as the writing key and `retired_hex` as
    /// decrypt-only keys. Blank retired keys, and one equal to the primary,
    /// are skipped, as in v2.
    ///
    /// # Errors
    /// [`Error::InvalidKey`] if any key is not 64 hex characters.
    pub fn new<S: AsRef<str>>(primary_hex: &str, retired_hex: &[S]) -> Result<Keyring, Error> {
        let primary = Entry::new(primary_hex)?;
        let mut retired = Vec::new();
        for h in retired_hex {
            let h = h.as_ref();
            if h.trim().is_empty() {
                continue;
            }
            let entry = Entry::new(h)?;
            if entry.id != primary.id && !retired.iter().any(|e: &Entry| e.id == entry.id) {
                retired.push(entry);
            }
        }
        Ok(Keyring { primary, retired })
    }

    /// The primary key's id, as `enc:v2:` values name it.
    pub fn primary_key_id(&self) -> &str {
        &self.primary.id
    }

    /// Encrypts with the primary key, as `enc:v2:<id>:<base64>`. An empty
    /// string stays empty, as in v2.
    ///
    /// # Errors
    /// [`Error::Random`] if no nonce could be drawn.
    pub fn encrypt(&self, plaintext: &str) -> Result<String, Error> {
        if plaintext.is_empty() {
            return Ok(String::new());
        }
        let sealed = seal(&self.primary.key, plaintext.as_bytes())?;
        let mut out = String::with_capacity(PREFIX_V2.len() + 9 + sealed.len().div_ceil(3) * 4);
        out.push_str(PREFIX_V2);
        out.push_str(&self.primary.id);
        out.push(':');
        STANDARD_NO_PAD.encode_string(&sealed, &mut out);
        Ok(out)
    }

    /// Decrypts a stored value. A value that is not encrypted is returned as
    /// it is, because v2 stored credentials in the clear before it had keys.
    ///
    /// # Errors
    /// See [`Error`].
    pub fn decrypt(&self, value: &str) -> Result<String, Error> {
        if !is_encrypted(value) {
            return Ok(value.to_owned());
        }
        let (id, payload) = split(value)?;
        match id {
            Some(id) => {
                let entry = self.entry_for(id).ok_or_else(|| Error::UnknownKey(id.to_owned()))?;
                open(&entry.key, payload)
            }
            None => std::iter::once(&self.primary)
                .chain(self.retired.iter())
                .find_map(|e| open(&e.key, payload.clone()).ok())
                .ok_or(Error::Undecryptable),
        }
    }

    /// Whether `value` was written with a key other than the primary one, so a
    /// key change still has to rewrite it. v1 values have no key id and are
    /// never reported, as in v2.
    pub fn needs_rotation(&self, value: &str) -> bool {
        if value.is_empty() || !is_encrypted(value) {
            return false;
        }
        match split(value) {
            Ok((Some(id), _)) => id != self.primary.id,
            _ => false,
        }
    }

    fn entry_for(&self, id: &str) -> Option<&Entry> {
        std::iter::once(&self.primary)
            .chain(self.retired.iter())
            .find(|e| e.id == id)
    }
}

/// Whether a stored value is in one of the encrypted forms.
pub fn is_encrypted(value: &str) -> bool {
    value.starts_with(PREFIX_V1) || value.starts_with(PREFIX_V2)
}

/// Splits `PANMAIL_SECRET_KEYS_RETIRED`'s comma-separated keys.
pub fn parse_retired_keys(value: &str) -> Vec<String> {
    value
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .collect()
}

/// A new random 32-byte key, in hex.
///
/// # Errors
/// [`Error::Random`] if the system's random source failed.
pub fn generate_key() -> Result<String, Error> {
    let mut key = [0u8; 32];
    aws_lc_rs::rand::fill(&mut key).map_err(|_| Error::Random)?;
    Ok(encode_hex(&key))
}

/// The database password in `db_config.yaml`: `enc:` then AES-GCM under
/// `auth.symmetric_key`, in padded base64.
pub mod config_password {
    use super::{Error, STANDARD, UnboundKey, open, seal};
    use aws_lc_rs::aead::LessSafeKey;
    use base64::Engine;

    /// The prefix an encrypted password carries in the file.
    pub const PREFIX: &str = "enc:";

    fn key(key_hex: &str) -> Result<LessSafeKey, Error> {
        let raw = super::decode_hex(key_hex).ok_or(Error::InvalidKey)?;
        // Go's aes.NewCipher takes 16, 24 or 32 bytes. v2 always generates 32;
        // a hand-written 16 still works there and here.
        let alg = match raw.len() {
            16 => &super::AES_128_GCM,
            32 => &super::AES_256_GCM,
            _ => return Err(Error::InvalidKey),
        };
        Ok(LessSafeKey::new(
            UnboundKey::new(alg, &raw).map_err(|_| Error::InvalidKey)?,
        ))
    }

    /// Decrypts the part after `enc:`.
    ///
    /// # Errors
    /// See [`Error`].
    pub fn decrypt(cipher_base64: &str, key_hex: &str) -> Result<String, Error> {
        let key = key(key_hex)?;
        let data = STANDARD.decode(cipher_base64).map_err(|_| Error::InvalidBase64)?;
        open(&key, data)
    }

    /// Encrypts a password, without the `enc:` prefix.
    ///
    /// # Errors
    /// See [`Error`].
    pub fn encrypt(plaintext: &str, key_hex: &str) -> Result<String, Error> {
        let key = key(key_hex)?;
        Ok(STANDARD.encode(seal(&key, plaintext.as_bytes())?))
    }
}

fn split(value: &str) -> Result<(Option<&str>, Vec<u8>), Error> {
    let (id, encoded) = if let Some(rest) = value.strip_prefix(PREFIX_V2) {
        let (id, enc) = rest.split_once(':').ok_or(Error::MissingKeyId)?;
        (Some(id), enc)
    } else if let Some(rest) = value.strip_prefix(PREFIX_V1) {
        (None, rest)
    } else {
        return Err(Error::InvalidBase64);
    };
    let raw = STANDARD_NO_PAD.decode(encoded).map_err(|_| Error::InvalidBase64)?;
    Ok((id, raw))
}

/// Nonce first, then the ciphertext and its tag: Go's `aead.Seal(nonce, nonce, ...)`.
fn seal(key: &LessSafeKey, plaintext: &[u8]) -> Result<Vec<u8>, Error> {
    let mut nonce = [0u8; NONCE_LEN];
    aws_lc_rs::rand::fill(&mut nonce).map_err(|_| Error::Random)?;
    let mut out = Vec::with_capacity(NONCE_LEN + plaintext.len() + TAG_LEN);
    out.extend_from_slice(&nonce);
    let mut body = plaintext.to_vec();
    key.seal_in_place_append_tag(Nonce::assume_unique_for_key(nonce), Aad::empty(), &mut body)
        .map_err(|_| Error::Random)?;
    out.extend_from_slice(&body);
    Ok(out)
}

fn open(key: &LessSafeKey, mut raw: Vec<u8>) -> Result<String, Error> {
    if raw.len() < NONCE_LEN {
        return Err(Error::TooShort);
    }
    let mut body = raw.split_off(NONCE_LEN);
    let nonce = Nonce::try_assume_unique_for_key(&raw).map_err(|_| Error::TooShort)?;
    let plain = key
        .open_in_place(nonce, Aad::empty(), &mut body)
        .map_err(|_| Error::Undecryptable)?;
    let len = plain.len();
    body.truncate(len);
    String::from_utf8(body).map_err(|_| Error::NotUtf8)
}

fn key_id(key: &[u8]) -> String {
    let sum = digest(&SHA256, key);
    encode_hex(sum.as_ref().get(..4).unwrap_or_default())
}

fn encode_hex(bytes: &[u8]) -> String {
    const DIGITS: &[u8; 16] = b"0123456789abcdef";
    let mut s = String::with_capacity(bytes.len() * 2);
    for b in bytes {
        for n in [b >> 4, b & 0x0f] {
            s.push(char::from(DIGITS.get(usize::from(n)).copied().unwrap_or(b'0')));
        }
    }
    s
}

fn decode_hex(s: &str) -> Option<Vec<u8>> {
    fn nibble(c: u8) -> Option<u8> {
        match c {
            b'0'..=b'9' => Some(c - b'0'),
            b'a'..=b'f' => Some(c - b'a' + 10),
            b'A'..=b'F' => Some(c - b'A' + 10),
            _ => None,
        }
    }
    let bytes = s.as_bytes();
    if !bytes.len().is_multiple_of(2) {
        return None;
    }
    bytes
        .chunks_exact(2)
        .map(|p| match p {
            [hi, lo] => Some(nibble(*hi)? << 4 | nibble(*lo)?),
            _ => None,
        })
        .collect()
}
