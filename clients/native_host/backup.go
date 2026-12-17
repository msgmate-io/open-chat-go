package nativehost

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// newHostToken returns a 256-bit hex token used to authenticate the embedded
// page against the loopback host API.
func newHostToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("nativehost: generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// newServerID returns a random, filesystem-safe server identifier.
func newServerID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		// A collision on a fallback timestamp is still better than failing an
		// add-server call; EnsureDefaultServers de-duplicates later.
		return fmt.Sprintf("srv-%d", os.Getpid())
	}
	return "srv-" + hex.EncodeToString(buf)
}

// writeServerBackup writes a portable zip containing the SQLite database (and
// its WAL/SHM companions) plus the server's config entry. The zip lays the
// database under database/ so a future import can restore it verbatim.
func writeServerBackup(dbPath string, server ServerConfig, dest string) error {
	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	writer := zip.NewWriter(file)
	writeFile := func(name string, path string) error {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name
		header.Method = zip.Deflate
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		source, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() {
			_ = source.Close()
		}()
		_, err = io.Copy(entry, source)
		return err
	}

	base := filepath.Base(dbPath)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := writeFile("database/"+base+suffix, dbPath+suffix); err != nil {
			_ = writer.Close()
			return err
		}
	}

	configEntry, err := writer.Create("server.json")
	if err != nil {
		_ = writer.Close()
		return err
	}
	payload, err := json.MarshalIndent(server, "", "  ")
	if err != nil {
		_ = writer.Close()
		return err
	}
	if _, err := configEntry.Write(payload); err != nil {
		_ = writer.Close()
		return err
	}

	if err := writer.Close(); err != nil {
		return err
	}
	return file.Sync()
}
