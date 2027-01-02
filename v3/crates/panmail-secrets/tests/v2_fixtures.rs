//! Values panmail v2 wrote (`v3/fixtures/keyring.json`, made by
//! `v3/fixtures/gen`), read back here.
#![allow(clippy::unwrap_used, clippy::indexing_slicing)]

use panmail_secrets::{Error, Keyring, is_encrypted};
use serde::Deserialize;

#[derive(Deserialize)]
struct Case {
    name: String,
    stored: String,
    plaintext: String,
}

#[derive(Deserialize)]
struct Fixture {
    primary: String,
    retired: Vec<String>,
    key_ids: Vec<String>,
    cases: Vec<Case>,
}

fn fixture() -> Fixture {
    let raw = include_str!("../../../fixtures/keyring.json");
    serde_json::from_str(raw).unwrap()
}

#[test]
fn reads_every_value_v2_wrote() {
    let f = fixture();
    let ring = Keyring::new(&f.primary, &f.retired).unwrap();
    for c in &f.cases {
        assert_eq!(
            ring.decrypt(&c.stored).as_deref(),
            Ok(c.plaintext.as_str()),
            "{}",
            c.name
        );
    }
}

#[test]
fn key_ids_match_v2() {
    let f = fixture();
    assert_eq!(
        Keyring::new::<&str>(&f.primary, &[]).unwrap().primary_key_id(),
        f.key_ids[0]
    );
    assert_eq!(
        Keyring::new::<&str>(&f.retired[0], &[]).unwrap().primary_key_id(),
        f.key_ids[1]
    );
}

#[test]
fn a_value_under_a_key_no_longer_configured_names_the_key() {
    let f = fixture();
    let ring = Keyring::new::<&str>(&f.primary, &[]).unwrap();
    let retired = f.cases.iter().find(|c| c.name == "v2 retired key").unwrap();
    assert_eq!(
        ring.decrypt(&retired.stored),
        Err(Error::UnknownKey(f.key_ids[1].clone()))
    );
    let legacy = f.cases.iter().find(|c| c.name == "v1 retired key").unwrap();
    assert_eq!(ring.decrypt(&legacy.stored), Err(Error::Undecryptable));
}

#[test]
fn rotation_is_reported_as_v2_reports_it() {
    let f = fixture();
    let ring = Keyring::new(&f.primary, &f.retired).unwrap();
    for c in &f.cases {
        let expected = c.name == "v2 retired key";
        assert_eq!(ring.needs_rotation(&c.stored), expected, "{}", c.name);
    }
}

#[test]
fn what_v3_writes_has_v2s_shape_and_reads_back() {
    let f = fixture();
    let ring = Keyring::new(&f.primary, &f.retired).unwrap();
    let stored = ring.encrypt("smtp-password").unwrap();
    assert!(stored.starts_with(&format!("enc:v2:{}:", f.key_ids[0])));
    assert!(!stored.ends_with('='), "v2 writes unpadded base64");
    assert!(is_encrypted(&stored));
    assert_eq!(ring.decrypt(&stored).unwrap(), "smtp-password");
    assert_eq!(ring.encrypt("").unwrap(), "");
}

#[test]
fn a_tampered_value_is_refused() {
    let f = fixture();
    let ring = Keyring::new(&f.primary, &f.retired).unwrap();
    let mut stored = ring.encrypt("smtp-password").unwrap();
    let last = stored.pop().unwrap();
    stored.push(if last == 'A' { 'B' } else { 'A' });
    assert!(ring.decrypt(&stored).is_err());
    assert_eq!(ring.decrypt("enc:v2:nokeyid"), Err(Error::MissingKeyId));
    // v1 names no key, so every key is tried and none opens it, as in v2.
    assert_eq!(ring.decrypt("enc:v1:AAAA"), Err(Error::Undecryptable));
}

#[test]
fn keys_that_are_not_32_bytes_of_hex_are_refused() {
    assert_eq!(Keyring::new::<&str>("abcd", &[]).err(), Some(Error::InvalidKey));
    assert_eq!(
        Keyring::new::<&str>(&"zz".repeat(32), &[]).err(),
        Some(Error::InvalidKey)
    );
    let key = panmail_secrets::generate_key().unwrap();
    assert_eq!(key.len(), 64);
    assert!(
        Keyring::new::<&str>(&format!("  {key}\n"), &[]).is_ok(),
        "v2 trims whitespace"
    );
}

#[test]
fn retired_keys_parse_as_in_v2() {
    assert_eq!(panmail_secrets::parse_retired_keys(" a, ,b,"), vec!["a", "b"]);
}
