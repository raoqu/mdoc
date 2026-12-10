// Package publishedsite serves password protected publications. The public
// directory contains only ciphertext; its key and password verifier stay outside
// the web root, so a misconfigured static host cannot expose the documents.
package publishedsite

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/crypto/bcrypt"
)

const BundleName = "mdoc-site.enc"

type Credentials struct {
	PasswordHash string `json:"passwordHash"`
	Key          string `json:"key"`
}

func NewCredentials(password string) (Credentials, error) {
	if len([]rune(password)) < 8 || len(password) > 72 {
		return Credentials{}, errors.New("访问密码至少 8 个字符，且不能超过 72 字节")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return Credentials{}, err
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return Credentials{}, err
	}
	return Credentials{string(hash), base64.RawStdEncoding.EncodeToString(key)}, nil
}

func (c Credentials) aead() (cipher.AEAD, error) {
	key, err := base64.RawStdEncoding.DecodeString(c.Key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid publication key")
	}
	if _, err = bcrypt.Cost([]byte(c.PasswordHash)); err != nil {
		return nil, errors.New("invalid publication password verifier")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (c Credentials) Validate() error {
	_, err := c.aead()
	return err
}

// Seal replaces a generated site with an authenticated, encrypted ZIP archive.
// The caller stages this directory and commits it only after Seal succeeds.
func Seal(directory string, credentials Credentials) error {
	aead, err := credentials.aead()
	if err != nil {
		return err
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	err = filepath.WalkDir(directory, func(filename string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("publication contains a non-regular file")
		}
		relative, err := filepath.Rel(directory, filename)
		if err != nil {
			return err
		}
		writer, err := archive.Create(filepath.ToSlash(relative))
		if err != nil {
			return err
		}
		file, err := os.Open(filename)
		if err != nil {
			return err
		}
		_, err = io.Copy(writer, file)
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		return err
	})
	if err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	sealed := aead.Seal(nonce, nonce, buffer.Bytes(), []byte(BundleName))
	if err = os.RemoveAll(directory); err != nil {
		return err
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(directory, BundleName), sealed, 0600); err != nil {
		return err
	}
	// A static host remains closed and explains the required server setup.
	return os.WriteFile(filepath.Join(directory, "index.html"), []byte(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="robots" content="noindex"><title>需要密码访问</title><h1>需要密码访问</h1><p>此站点已启用密码保护，请由管理员启用 Mdoc 发布服务后登录。</p></html>`), 0600)
}

func openBundle(data []byte, credentials Credentials) (*zip.Reader, error) {
	aead, err := credentials.aead()
	if err != nil {
		return nil, err
	}
	if len(data) < aead.NonceSize() {
		return nil, errors.New("invalid publication bundle")
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte(BundleName))
	if err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(plain), int64(len(plain)))
}
