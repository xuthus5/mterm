package credential

import (
	"os"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

// Adapter implements the application key-file port over local files.
type Adapter struct{}

var _ application.KeyFilePort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) ExpandPath(path string) (string, error) { return ExpandPath(path) }

func (Adapter) CheckKey(path string) (model.KeyFileInfo, error) {
	info, err := CheckKey(path)
	return model.KeyFileInfo{
		Exists: info.Exists, Encrypted: info.Encrypted,
		OpenPerm: info.OpenPerm, PublicKey: info.PublicKey,
	}, err
}

func (Adapter) ScanDir(dir string) ([]model.LocalKeyInfo, error) {
	items, err := ScanDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]model.LocalKeyInfo, 0, len(items))
	for _, item := range items {
		out = append(out, model.LocalKeyInfo{
			Name: item.Name, Path: item.Path, PublicKey: item.PublicKey,
			Encrypted: item.Encrypted, OpenPerm: item.OpenPerm,
		})
	}
	return out, nil
}

func (Adapter) GenerateEd25519(dir, name, comment string) (string, string, string, error) {
	return GenerateEd25519(dir, name, comment)
}

func (Adapter) ReadFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
