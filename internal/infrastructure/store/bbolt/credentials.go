package store

import (
	"errors"
	"fmt"
	"strings"

	bolt "go.etcd.io/bbolt"
)

var errEmptyCredentialAccount = errors.New("凭据键为空")

// Credential returns a stored credential.
func (s *Store) Credential(account string) (string, error) {
	if strings.TrimSpace(account) == "" {
		return "", errEmptyCredentialAccount
	}
	var value string
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketCredentials)
		if err != nil {
			return err
		}
		raw := b.Get([]byte(account))
		if raw == nil {
			return fmt.Errorf("%w: 凭据 %s", ErrNotFound, account)
		}
		value = string(append([]byte(nil), raw...))
		return nil
	})
	return value, err
}

// SetCredential stores a credential. Empty value removes it.
func (s *Store) SetCredential(account, value string) error {
	if strings.TrimSpace(account) == "" {
		return errEmptyCredentialAccount
	}
	if value == "" {
		return s.DeleteCredential(account)
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketCredentials)
		if err != nil {
			return err
		}
		return b.Put([]byte(account), []byte(value))
	})
}

// DeleteCredential removes a credential; a missing entry is not an error.
func (s *Store) DeleteCredential(account string) error {
	if strings.TrimSpace(account) == "" {
		return errEmptyCredentialAccount
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketCredentials)
		if err != nil {
			return err
		}
		return b.Delete([]byte(account))
	})
}

// DeleteHostCredentials removes every credential for hostID.
func (s *Store) DeleteHostCredentials(hostID string) error {
	if strings.TrimSpace(hostID) == "" {
		return errors.New("主机 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		return deleteCredentialPrefix(tx, hostID+"#")
	})
}

func deleteCredentialPrefix(tx *bolt.Tx, prefix string) error {
	b, err := requireBucket(tx, bucketCredentials)
	if err != nil {
		return err
	}
	var keys [][]byte
	if err := b.ForEach(func(k, _ []byte) error {
		account := string(k)
		if strings.HasPrefix(account, prefix) && !reservedApplicationCredential(account) {
			keys = append(keys, append([]byte(nil), k...))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := b.Delete(key); err != nil {
			return err
		}
	}
	return nil
}

func deleteCredentialPrefixUnreserved(tx *bolt.Tx, prefix string) error {
	b, err := requireBucket(tx, bucketCredentials)
	if err != nil {
		return err
	}
	var keys [][]byte
	if err := b.ForEach(func(k, _ []byte) error {
		if strings.HasPrefix(string(k), prefix) {
			keys = append(keys, append([]byte(nil), k...))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := b.Delete(key); err != nil {
			return err
		}
	}
	return nil
}

// reservedApplicationCredential reports keys that belong to application
// services rather than hosts. A user could configure a host whose ID equals
// "mcp" or "assistant"; deleting that host must never erase the MCP token or
// model provider keys stored in the same credentials bucket.
func reservedApplicationCredential(account string) bool {
	if account == "mcp#server_token" {
		return true
	}
	if strings.HasPrefix(account, "plugin#") {
		return true
	}
	return strings.HasPrefix(account, "assistant#provider#") && strings.HasSuffix(account, "#api_key")
}
