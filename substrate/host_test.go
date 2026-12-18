package substrate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnectRefusesWithoutTheVirgaRemote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	config := "default-remote: prod\nremotes:\n  prod:\n    addr: https://192.0.2.1:8443\n    protocol: incus\n"

	err := os.WriteFile(path, []byte(config), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	_, err = connect(path)
	if !errors.Is(err, ErrNoRemote) {
		t.Fatalf("connect = %v, want ErrNoRemote", err)
	}

	if !strings.Contains(err.Error(), "incus remote add virga unix://") {
		t.Fatalf("the error doesn't say how to add the remote: %v", err)
	}

	if time.Since(start) > time.Second {
		t.Fatalf("connect took %s, it must not dial", time.Since(start))
	}
}
