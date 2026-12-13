package nixplaybridge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestCredentialsRoundTrip(t *testing.T) {
	keyring.MockInit()
	if _, err := LoadCredentials("joyous-hub-nixplay", "me@example.com"); err == nil {
		t.Fatal("loaded a password that was never stored")
	}
	if err := SaveCredentials("joyous-hub-nixplay", "me@example.com", "s3cret"); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCredentials("joyous-hub-nixplay", "me@example.com")
	if err != nil || c.Email != "me@example.com" || c.Password != "s3cret" {
		t.Fatalf("got %+v, %v", c, err)
	}
	if _, err := LoadCredentials("joyous-hub-nixplay", ""); err == nil {
		t.Fatal("accepted an empty account")
	}
}

// Under systemd, a LoadCredential= file in $CREDENTIALS_DIRECTORY supplies
// the password without touching the keyring.
func TestLoadCredentialsSystemdCredential(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, systemdCredentialName), []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	c, err := LoadCredentials("joyous-hub-nixplay", "someone@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if c.Password != "s3cret" || c.Email != "someone@example.com" {
		t.Fatalf("got %+v", c)
	}
}
