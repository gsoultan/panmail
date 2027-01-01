// Command gen writes the golden fixtures that panmail v3 is tested against,
// using panmail v2's own code, so that v3 is checked against what v2 really
// writes and not against a reading of it.
//
//	go run . fixtures ../        # rewrite the JSON and YAML fixtures
//	go run . migrate <postgres-url> # apply v2's migrations to a database
//
// The second form is used by v3/scripts/schema-parity.sh, which migrates one
// database with v2 and another with v3 and compares their schemas.
package main

import (
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gsoultan/panmail/internal/config"
	"github.com/gsoultan/panmail/internal/migrate"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// Fixed keys, so that the fixtures are stable and the tests can name them.
// They protect nothing.
const (
	symmetricKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	dataKey      = "1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100"
	retiredKey   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: gen fixtures <dir> | gen migrate <postgres-url>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "fixtures":
		err = writeFixtures(os.Args[2])
	case "migrate":
		err = migratePostgres(os.Args[2])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func migratePostgres(url string) error {
	conn, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer conn.Close()
	return migrate.Run(conn, migrate.DialectPostgres)
}

type keyringCase struct {
	Name      string `json:"name"`
	Stored    string `json:"stored"`
	Plaintext string `json:"plaintext"`
}

type keyringFixture struct {
	Primary string        `json:"primary"`
	Retired []string      `json:"retired"`
	KeyIDs  []string      `json:"key_ids"`
	Cases   []keyringCase `json:"cases"`
}

func writeFixtures(dir string) error {
	if err := writeConfig(dir); err != nil {
		return err
	}
	return writeKeyring(dir)
}

// writeConfig saves a configuration through v2's config.Save, which encrypts
// the database password, and writes beside it what config.Load reads back.
func writeConfig(dir string) error {
	path := filepath.Join(dir, "db_config.yaml")
	config.SetConfigPath(path)

	fourteen, zero := 14, 0
	cfg := &config.Config{
		Database: db.Config{
			Type: "postgres", Host: "db.internal", Port: 5433, User: "panmail",
			Password: "pä$$word: with 'quotes' #and hash", DBName: "panmail",
			MaxOpenConns: 40, SSLMode: "verify-full",
		},
		Auth:    config.AuthConfig{SymmetricKey: symmetricKey},
		Secrets: config.SecretsConfig{DataKey: dataKey, RetiredDataKeys: []string{retiredKey}},
		App: config.AppConfig{
			BaseURL:              "https://mail.example.com",
			LogRetentionDays:     &fourteen,
			WebhookRetentionDays: &zero,
			MessageRetentionDays: 30,
			OutboxRetentionDays:  7,
			RetryPattern:         []string{"1m", "5m", "30m"},
		},
	}
	if err := config.Save(cfg); err != nil {
		return err
	}

	loaded, err := config.Load()
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(loaded, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "db_config.loaded.json"), append(out, '\n'), 0o644)
}

func writeKeyring(dir string) error {
	ring, err := secrets.NewKeyring(dataKey, retiredKey)
	if err != nil {
		return err
	}
	retiredRing, err := secrets.NewKeyring(retiredKey)
	if err != nil {
		return err
	}

	f := keyringFixture{
		Primary: dataKey,
		Retired: []string{retiredKey},
		KeyIDs:  []string{ring.PrimaryKeyID(), retiredRing.PrimaryKeyID()},
	}
	for _, c := range []struct{ name, text string }{
		{"ascii", "smtp-password"},
		{"unicode", "пароль — 密码 🔑"},
		{"long", strings.Repeat("0123456789abcdef", 64)},
	} {
		stored, err := ring.Encrypt(c.text)
		if err != nil {
			return err
		}
		f.Cases = append(f.Cases, keyringCase{Name: "v2 " + c.name, Stored: stored, Plaintext: c.text})
	}

	stored, err := retiredRing.Encrypt("written before the key change")
	if err != nil {
		return err
	}
	f.Cases = append(f.Cases, keyringCase{Name: "v2 retired key", Stored: stored, Plaintext: "written before the key change"})

	// v1 values carry no key id. Nothing in v2 writes them any more, but
	// databases from before key rotation still hold them, so the format is
	// built here the way the old code wrote it: nonce, then the sealed text,
	// in unpadded base64.
	for _, c := range []struct{ name, key, text string }{
		{"v1 primary key", dataKey, "legacy value"},
		{"v1 retired key", retiredKey, "legacy value under the old key"},
	} {
		v, err := sealV1(c.key, c.text)
		if err != nil {
			return err
		}
		if got, err := ring.Decrypt(v); err != nil || got != c.text {
			return fmt.Errorf("v2 cannot read its own v1 fixture %q: %v", c.name, err)
		}
		f.Cases = append(f.Cases, keyringCase{Name: c.name, Stored: v, Plaintext: c.text})
	}

	f.Cases = append(f.Cases, keyringCase{Name: "plain text passes through", Stored: "not encrypted", Plaintext: "not encrypted"})

	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "keyring.json"), append(out, '\n'), 0o644)
}

func sealV1(keyHex, text string) (string, error) {
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	// A fixed nonce is fine for a fixture and keeps the file stable.
	nonce := make([]byte, aead.NonceSize())
	for i := range nonce {
		nonce[i] = byte(i + 1)
	}
	return "enc:v1:" + base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(text), nil)), nil
}
