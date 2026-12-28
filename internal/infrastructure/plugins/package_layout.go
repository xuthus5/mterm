package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"mterm/internal/domain/plugin"
)

var supportedPluginTargets = map[string]bool{
	"linux-amd64": true, "linux-arm64": true,
	"windows-amd64": true, "windows-arm64": true,
	"darwin-amd64": true, "darwin-arm64": true,
}

// StagePluginDirectory prepares a clean plugin staging directory for signing.
// It rewrites only the platform target and binary path, copies bounded assets
// and README/LICENSE, and places the prebuilt executable under bin/.
func StagePluginDirectory(moduleDir, binaryName, target, builtBinary, stageDir string) error {
	moduleDir = filepath.Clean(strings.TrimSpace(moduleDir))
	if moduleDir == "" {
		return errors.New("插件模块目录为空")
	}
	if !supportedPluginTargets[target] {
		return fmt.Errorf("不支持的插件目标平台: %s", target)
	}
	if strings.TrimSpace(binaryName) == "" || strings.ContainsAny(binaryName, `/\`) {
		return errors.New("插件二进制名称无效")
	}
	info, err := os.Stat(builtBinary)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("插件二进制不可用")
	}
	manifestRaw, err := os.ReadFile(filepath.Join(moduleDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("读取插件 Manifest: %w", err)
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return err
	}
	ext := ""
	if strings.HasPrefix(target, "windows-") {
		ext = ".exe"
	}
	manifest.Target = target
	manifest.Runtime.Binary = "bin/" + binaryName + ext
	if err := plugin.ValidateManifest(manifest, target); err != nil {
		return err
	}
	if err := os.RemoveAll(stageDir); err != nil {
		return err
	}
	if err := ensurePrivateDir(stageDir); err != nil {
		return err
	}
	rewritten, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	rewritten = append(rewritten, '\n')
	if err := os.WriteFile(filepath.Join(stageDir, "manifest.json"), rewritten, 0o644); err != nil {
		return err
	}
	for _, name := range []string{"config.schema.json", "README.md", "LICENSE"} {
		raw, readErr := os.ReadFile(filepath.Join(moduleDir, name))
		if errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return readErr
		}
		if err := os.WriteFile(filepath.Join(stageDir, name), raw, 0o644); err != nil {
			return err
		}
	}
	assetsDir := filepath.Join(moduleDir, "assets")
	if info, statErr := os.Stat(assetsDir); statErr == nil && info.IsDir() {
		if err := copyResourceTree(assetsDir, filepath.Join(stageDir, "assets")); err != nil {
			return err
		}
	}
	binDir := filepath.Join(stageDir, "bin")
	if err := ensurePrivateDir(binDir); err != nil {
		return err
	}
	dstName := binaryName + ext
	if err := copyFileForPackage(builtBinary, filepath.Join(binDir, dstName), 0o755); err != nil {
		return err
	}
	return nil
}

func copyResourceTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("插件资源目录不允许符号链接")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("插件资源目录只允许普通文件")
		}
		return copyFileForPackage(path, target, 0o644)
	})
}

func copyFileForPackage(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
