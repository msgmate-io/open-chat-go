package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"backend/integrationboot"
)

type fakeConfigFileResolver struct {
	name string
	mode string
	seen []string
}

func (r *fakeConfigFileResolver) Name() string  { return r.name }
func (r *fakeConfigFileResolver) Enabled() bool { return true }
func (r *fakeConfigFileResolver) ResolveFile(_ context.Context, req integrationboot.ConfigFileRequest) ([]byte, bool, error) {
	if req.Path != "secrets/secret.txt" {
		return nil, false, nil
	}
	r.seen = append(r.seen, req.Path, req.BaseDir, req.ConfigSource, string(req.Raw))
	switch r.mode {
	case "password-error":
		if req.BootPassword == nil {
			return nil, true, os.ErrPermission
		}
		if _, err := req.BootPassword(); err != nil {
			return nil, true, err
		}
		return nil, true, os.ErrPermission
	default:
		if req.BootPassword == nil {
			return nil, true, os.ErrClosed
		}
		pw, err := req.BootPassword()
		if err != nil {
			return nil, true, err
		}
		if pw != "boot-pw" || string(req.Raw) != "ciphertext" {
			return nil, true, os.ErrInvalid
		}
		return []byte("decrypted-secret"), true, nil
	}
}

func TestLoadOpenChatConfigResolvesEncryptedFileViaHook(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "secret.txt"), []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolver := &fakeConfigFileResolver{name: "test-encrypted-file-resolver-1"}
	if err := integrationboot.RegisterConfigFileResolver(resolver); err != nil {
		t.Fatalf("register resolver: %v", err)
	}
	raw := []byte("env:\n  SECRET_VALUE: \"$file.secrets/secret.txt\"\n")
	cfg, err := loadOpenChatConfigWithBootPassword(raw, filepath.Join(dir, "open-chat.yaml"), func() (string, error) {
		return "boot-pw", nil
	})
	if err != nil {
		t.Fatalf("loadOpenChatConfigWithBootPassword: %v", err)
	}
	if cfg.Env["SECRET_VALUE"] != "decrypted-secret" {
		t.Fatalf("expected decrypted value, got %#v", cfg.Env["SECRET_VALUE"])
	}
	if len(resolver.seen) == 0 {
		t.Fatalf("resolver was not consulted")
	}
}

func TestLoadOpenChatConfigEncryptedFileFailsClosedWithoutPassword(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "secret.txt"), []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolver := &fakeConfigFileResolver{name: "test-encrypted-file-resolver-2"}
	if err := integrationboot.RegisterConfigFileResolver(resolver); err != nil {
		t.Fatalf("register resolver: %v", err)
	}
	raw := []byte("env:\n  SECRET_VALUE: \"$file.secrets/secret.txt\"\n")
	if _, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml")); err == nil {
		t.Fatalf("expected encrypted file without password resolver to fail closed")
	}
}

func TestLoadOpenChatConfigPasswordResolverErrorAbortsBoot(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "secret.txt"), []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolver := &fakeConfigFileResolver{name: "test-encrypted-file-resolver-3", mode: "password-error"}
	if err := integrationboot.RegisterConfigFileResolver(resolver); err != nil {
		t.Fatalf("register resolver: %v", err)
	}
	raw := []byte("env:\n  SECRET_VALUE: \"$file.secrets/secret.txt\"\n")
	_, err := loadOpenChatConfigWithBootPassword(raw, filepath.Join(dir, "open-chat.yaml"), func() (string, error) {
		return "", os.ErrPermission
	})
	if err == nil {
		t.Fatalf("expected password resolver error to abort boot")
	}
	if !strings.Contains(err.Error(), "$file.secrets/secret.txt") {
		t.Fatalf("expected error to name the failing link, got %v", err)
	}
}
