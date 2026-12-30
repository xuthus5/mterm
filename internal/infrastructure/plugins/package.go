package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"mterm/internal/domain/plugin"
)

const (
	maxPackageBytes      = 256 << 20
	maxExtractedBytes    = 256 << 20
	maxPackageFiles      = 10000
	maxPackageFileBytes  = 128 << 20
	maxPackageManifest   = 1 << 20
	maxPackageSignature  = 64 << 10
	maxPackageJSON       = 512 << 10
	maxPackageResource   = 512 << 10
	maxPackageIcon       = 256 << 10
	maxPackageDepth      = 16
	maxCompressionRatio  = 200
	maxCounterSignatures = 4
)

type PackageSignature struct {
	APIVersion        string             `json:"apiVersion"`
	PluginID          string             `json:"pluginId"`
	Version           string             `json:"version"`
	Target            string             `json:"target"`
	ManifestDigest    string             `json:"manifestDigest"`
	ContentDigest     string             `json:"contentDigest"`
	PublicKey         string             `json:"publicKey"`
	Signature         string             `json:"signature"`
	Countersignatures []CounterSignature `json:"countersignatures,omitempty"`
}

type CounterSignature struct {
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

type ParsedPackage struct {
	Preview       plugin.Manifest
	Files         map[string][]byte
	Signature     PackageSignature
	PackageDigest string
	ManifestRaw   []byte
	PublisherKey  string
	RotatedKey    string
}

// PublisherKeyMismatch reports a package whose own signature and digests are
// valid, but whose signer differs from the locally expected publisher key
// without a valid countersignature from that pinned key.
type PublisherKeyMismatch struct {
	Expected string
	Actual   string
}

func (e *PublisherKeyMismatch) Error() string {
	return fmt.Sprintf("插件发布者公钥不匹配；新公钥 %s 缺少固定公钥 %s 的轮换签名", e.Actual, e.Expected)
}

// ReadPackage reads a plugin package into memory, validates every path and
// resource before extraction, and verifies its manifest, digest and Ed25519
// publisher signature. When expectedKey is set, a package signed by a different
// key is accepted only when the pinned key countersigns the rotation statement.
func ReadPackage(path string, expectedTarget, expectedKey string) (ParsedPackage, error) {
	parsed, _, err := readPackage(path, expectedTarget, expectedKey, true)
	return parsed, err
}

// readPackageLenient still requires a fully self-consistent package and a
// valid primary Ed25519 signature. Only a missing rotation countersignature
// from expectedKey is returned as a structured mismatch instead of an error.
func readPackageLenient(path, expectedTarget, expectedKey string) (ParsedPackage, *PublisherKeyMismatch, error) {
	return readPackage(path, expectedTarget, expectedKey, false)
}

func readPackage(path string, expectedTarget, expectedKey string, strictKey bool) (ParsedPackage, *PublisherKeyMismatch, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ParsedPackage{}, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPackageBytes {
		return ParsedPackage{}, nil, errors.New("插件包大小或类型无效")
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ParsedPackage{}, nil, fmt.Errorf("打开插件包: %w", err)
	}
	defer zr.Close()
	if len(zr.File) == 0 || len(zr.File) > maxPackageFiles {
		return ParsedPackage{}, nil, errors.New("插件包文件数量无效")
	}
	files := make(map[string][]byte, len(zr.File))
	modes := make(map[string]os.FileMode, len(zr.File))
	var total int64
	for _, f := range zr.File {
		isDir := f.FileInfo().IsDir()
		name, safe := cleanArchiveName(f.Name, isDir)
		if !safe {
			return ParsedPackage{}, nil, fmt.Errorf("插件包路径不安全: %q", f.Name)
		}
		if strings.Count(name, "/")+1 > maxPackageDepth {
			return ParsedPackage{}, nil, fmt.Errorf("插件包路径层级过深: %s", name)
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return ParsedPackage{}, nil, fmt.Errorf("插件包包含符号链接: %s", name)
		}
		if isDir {
			if mode.Type() != os.ModeDir && mode.Type() != 0 {
				return ParsedPackage{}, nil, fmt.Errorf("插件包目录类型无效: %s", name)
			}
			continue
		}
		if mode.Type() != 0 {
			return ParsedPackage{}, nil, fmt.Errorf("插件包含非普通文件: %s", name)
		}
		if f.UncompressedSize64 > maxPackageFileBytes || f.UncompressedSize64 > uint64(maxExtractedBytes) {
			return ParsedPackage{}, nil, fmt.Errorf("插件文件过大: %s", name)
		}
		if f.UncompressedSize64 > 1<<20 && f.CompressedSize64 > 0 && f.UncompressedSize64/f.CompressedSize64 > maxCompressionRatio {
			return ParsedPackage{}, nil, fmt.Errorf("插件文件压缩比异常: %s", name)
		}
		if _, exists := files[name]; exists {
			return ParsedPackage{}, nil, fmt.Errorf("插件包文件重复: %s", name)
		}
		limit := int64(maxPackageFileBytes)
		switch {
		case name == "manifest.json":
			limit = maxPackageManifest
		case name == "signature.json":
			limit = maxPackageSignature
		case strings.HasSuffix(name, ".json"):
			limit = maxPackageJSON
		case strings.HasSuffix(strings.ToLower(name), ".svg"), strings.HasSuffix(strings.ToLower(name), ".png"):
			limit = maxPackageIcon
		case strings.EqualFold(name, "README.md"), strings.EqualFold(name, "LICENSE"):
			limit = maxPackageResource
		}
		rc, err := f.Open()
		if err != nil {
			return ParsedPackage{}, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if err != nil {
			return ParsedPackage{}, nil, err
		}
		if int64(len(data)) > limit {
			return ParsedPackage{}, nil, fmt.Errorf("插件文件超过上限: %s", name)
		}
		total += int64(len(data))
		if total > maxExtractedBytes {
			return ParsedPackage{}, nil, errors.New("插件包解压大小超过上限")
		}
		files[name] = data
		modes[name] = f.Mode()
	}
	manifestRaw, ok := files["manifest.json"]
	if !ok || len(manifestRaw) == 0 || len(manifestRaw) > maxPackageManifest {
		return ParsedPackage{}, nil, errors.New("插件包缺少合法 manifest.json")
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return ParsedPackage{}, nil, fmt.Errorf("解析插件 Manifest: %w", err)
	}
	if err := plugin.ValidateManifest(manifest, expectedTarget); err != nil {
		return ParsedPackage{}, nil, err
	}
	if _, ok := files[manifest.Runtime.Binary]; !ok {
		return ParsedPackage{}, nil, fmt.Errorf("插件包缺少声明的运行文件: %s", manifest.Runtime.Binary)
	}
	if !strings.HasPrefix(manifest.Target, "windows-") && modes[manifest.Runtime.Binary]&0o111 == 0 && modes[manifest.Runtime.Binary] != 0 {
		return ParsedPackage{}, nil, errors.New("插件运行文件未设置可执行权限")
	}
	if err := validatePackageResources(manifest, files); err != nil {
		return ParsedPackage{}, nil, err
	}
	sigRaw, ok := files["signature.json"]
	if !ok || len(sigRaw) > maxPackageSignature {
		return ParsedPackage{}, nil, errors.New("插件包缺少 signature.json")
	}
	var sig PackageSignature
	decoder := json.NewDecoder(bytes.NewReader(sigRaw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&sig); err != nil {
		return ParsedPackage{}, nil, fmt.Errorf("解析插件签名: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ParsedPackage{}, nil, errors.New("插件签名包含多余内容")
	}
	publisherKey, rotatedKey, mismatch, err := verifyPackageSignature(sig, manifest, manifestRaw, files, expectedKey, strictKey)
	if err != nil {
		return ParsedPackage{}, nil, err
	}
	packageDigest, err := fileDigest(path)
	if err != nil {
		return ParsedPackage{}, nil, err
	}
	return ParsedPackage{
		Preview: manifest, Files: files, Signature: sig, PackageDigest: packageDigest,
		ManifestRaw: append([]byte(nil), manifestRaw...), PublisherKey: publisherKey,
		RotatedKey: rotatedKey,
	}, mismatch, nil
}

func verifyPackageSignature(sig PackageSignature, manifest plugin.Manifest, manifestRaw []byte, files map[string][]byte, expectedKey string, strictKey bool) (string, string, *PublisherKeyMismatch, error) {
	if sig.APIVersion != plugin.APIVersion || sig.PluginID != manifest.ID || sig.Version != manifest.Version || sig.Target != manifest.Target {
		return "", "", nil, errors.New("插件签名元数据与 Manifest 不匹配")
	}
	if sig.ManifestDigest == "" || sig.ContentDigest == "" || sig.PublicKey == "" || sig.Signature == "" {
		return "", "", nil, errors.New("插件签名不完整")
	}
	if len(sig.Countersignatures) > maxCounterSignatures {
		return "", "", nil, errors.New("插件轮换签名数量超过上限")
	}
	actualManifestDigest := plugin.ManifestDigest(manifestRaw)
	if !strings.EqualFold(sig.ManifestDigest, actualManifestDigest) {
		return "", "", nil, errors.New("插件 Manifest 摘要不匹配")
	}
	contentDigest, err := packageContentDigest(files)
	if err != nil {
		return "", "", nil, err
	}
	if !strings.EqualFold(sig.ContentDigest, contentDigest) {
		return "", "", nil, errors.New("插件内容摘要不匹配")
	}
	primaryPub, err := decodePublicKey(sig.PublicKey)
	if err != nil {
		return "", "", nil, err
	}
	primarySig, err := decodeSignature(sig.Signature)
	if err != nil || !ed25519.Verify(primaryPub, packageStatement(sig, manifest), primarySig) {
		return "", "", nil, errors.New("插件包签名验证失败")
	}
	expectedKey = strings.TrimSpace(expectedKey)
	actualKey := strings.TrimSpace(sig.PublicKey)
	if expectedKey == "" || expectedKey == actualKey {
		return actualKey, "", nil, nil
	}
	expectedPub, err := decodePublicKey(expectedKey)
	if err != nil {
		return "", "", nil, errors.New("插件固定发布者公钥格式无效")
	}
	for _, counter := range sig.Countersignatures {
		if strings.TrimSpace(counter.PublicKey) != expectedKey {
			continue
		}
		signature, err := decodeSignature(counter.Signature)
		if err != nil {
			return "", "", nil, errors.New("插件轮换签名格式无效")
		}
		statement := rotationStatement(sig, manifest, strings.TrimSpace(counter.PublicKey))
		if !ed25519.Verify(expectedPub, statement, signature) {
			return "", "", nil, errors.New("插件轮换签名验证失败")
		}
		return expectedKey, actualKey, nil, nil
	}
	mismatch := &PublisherKeyMismatch{Expected: expectedKey, Actual: actualKey}
	if strictKey {
		return "", "", nil, mismatch
	}
	return actualKey, "", mismatch, nil
}

func decodeSignature(text string) ([]byte, error) {
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(signature) != ed25519.SignatureSize {
		return nil, errors.New("签名格式无效")
	}
	return signature, nil
}

func packageStatement(sig PackageSignature, manifest plugin.Manifest) []byte {
	return []byte(strings.Join([]string{
		"mterm-plugin-package-v1", plugin.APIVersion, manifest.ID, manifest.Version,
		manifest.Target, sig.ManifestDigest, sig.ContentDigest, sig.PublicKey,
	}, "\x00"))
}

func rotationStatement(sig PackageSignature, manifest plugin.Manifest, nextKey string) []byte {
	return []byte(strings.Join([]string{
		"mterm-plugin-key-rotation-v1", plugin.APIVersion, manifest.ID, manifest.Version,
		manifest.Target, sig.ManifestDigest, sig.ContentDigest, sig.PublicKey, nextKey,
	}, "\x00"))
}

func packageContentDigest(files map[string][]byte) (string, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		if name == "signature.json" || name == "manifest.json" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00", name, len(files[name]), hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validatePackageResources(manifest plugin.Manifest, files map[string][]byte) error {
	if manifest.Config != nil {
		raw, ok := files[manifest.Config.Schema]
		if !ok {
			return fmt.Errorf("插件包缺少配置 Schema: %s", manifest.Config.Schema)
		}
		if len(raw) > maxPackageJSON || !json.Valid(raw) {
			return errors.New("插件配置 Schema 不是合法 JSON 或超过上限")
		}
	}
	for _, entry := range manifest.Entries {
		if entry.Icon == "" {
			continue
		}
		raw, ok := files[entry.Icon]
		if !ok {
			return fmt.Errorf("插件包缺少入口图标: %s", entry.Icon)
		}
		if err := validateIconResource(entry.Icon, raw); err != nil {
			return err
		}
	}
	for name, raw := range files {
		if name == "manifest.json" || name == "signature.json" || strings.HasPrefix(name, manifest.Runtime.Binary) {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".svg") || strings.HasSuffix(lower, ".png") {
			if err := validateIconResource(name, raw); err != nil {
				return err
			}
		}
		if strings.HasSuffix(lower, ".json") {
			if err := validateJSONTextResource(raw); err != nil {
				return fmt.Errorf("插件 JSON 资源无效: %s", name)
			}
		}
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt") || strings.EqualFold(name, "LICENSE") {
			if err := validateTextResource(raw); err != nil {
				return fmt.Errorf("插件文本资源无效 %s: %w", name, err)
			}
		}
	}
	return nil
}

// verifyVersionDirectorySignature re-verifies an installed version directory
// using the same package statement, manifest digest, content digest and pinned
// publisher key rules as a downloaded archive. Rollback must never activate a
// directory whose files were modified after installation.
func verifyVersionDirectorySignature(dir string, manifestRaw []byte, expectedKey string) error {
	files := map[string][]byte{}
	fileCount := 0
	var totalBytes int64
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("插件版本目录包含符号链接")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("插件版本目录包含非普通文件")
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.Count(rel, "/")+1 > maxPackageDepth {
			return fmt.Errorf("插件版本路径层级过深: %s", rel)
		}
		fileCount++
		if fileCount > maxPackageFiles {
			return errors.New("插件版本文件数量超过上限")
		}
		limit := int64(maxPackageFileBytes)
		switch {
		case rel == "manifest.json":
			limit = maxPackageManifest
		case rel == "signature.json":
			limit = maxPackageSignature
		case strings.HasSuffix(rel, ".json"):
			limit = maxPackageJSON
		case strings.HasSuffix(strings.ToLower(rel), ".svg"), strings.HasSuffix(strings.ToLower(rel), ".png"):
			limit = maxPackageIcon
		case strings.EqualFold(rel, "README.md"), strings.EqualFold(rel, "LICENSE"):
			limit = maxPackageResource
		}
		if info.Size() > limit {
			return fmt.Errorf("插件版本文件超过上限: %s", rel)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if int64(len(raw)) > limit {
			return fmt.Errorf("插件版本文件超过上限: %s", rel)
		}
		totalBytes += int64(len(raw))
		if totalBytes > maxExtractedBytes {
			return errors.New("插件版本目录大小超过上限")
		}
		files[rel] = raw
		return nil
	})
	if err != nil {
		return err
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return err
	}
	diskManifest, ok := files["manifest.json"]
	if !ok || !bytes.Equal(diskManifest, manifestRaw) {
		return errors.New("插件版本 Manifest 与安装记录不一致")
	}
	sigRaw, ok := files["signature.json"]
	if !ok {
		return errors.New("插件版本缺少签名元数据")
	}
	var sig PackageSignature
	decoder := json.NewDecoder(bytes.NewReader(sigRaw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&sig); err != nil {
		return fmt.Errorf("解析插件版本签名: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("插件版本签名包含多余内容")
	}
	if _, _, _, err := verifyPackageSignature(sig, manifest, manifestRaw, files, expectedKey, true); err != nil {
		return err
	}
	if _, ok := files[manifest.Runtime.Binary]; !ok {
		return errors.New("插件版本缺少声明的运行文件")
	}
	if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(manifest.Runtime.Binary))); err != nil || !info.Mode().IsRegular() ||
		(runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return errors.New("插件版本运行文件不可执行")
	}
	return nil
}

func validateTextResource(raw []byte) error {
	if len(raw) > maxPackageResource || !utf8.Valid(raw) {
		return errors.New("大小超限或不是 UTF-8")
	}
	for _, r := range string(raw) {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return errors.New("包含控制字符")
		}
	}
	return nil
}

func validateJSONTextResource(raw []byte) error {
	if err := validateTextResource(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return errors.New("JSON 语法无效")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("JSON 包含额外内容")
	}
	var walk func(any, int) error
	walk = func(item any, depth int) error {
		if depth > 64 {
			return errors.New("JSON 嵌套过深")
		}
		switch typed := item.(type) {
		case map[string]any:
			for key, child := range typed {
				if err := validateTextResource([]byte(key)); err != nil {
					return err
				}
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range typed {
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		case string:
			if len(typed) > maxPackageResource {
				return errors.New("JSON 字符串超过上限")
			}
			for _, r := range typed {
				if r == '\n' || r == '\r' || r == '\t' {
					continue
				}
				if r < 0x20 || r == 0x7f {
					return errors.New("JSON 字符串包含控制字符")
				}
			}
		}
		return nil
	}
	return walk(value, 0)
}

func validateIconResource(name string, raw []byte) error {
	if len(raw) == 0 || len(raw) > maxPackageIcon {
		return fmt.Errorf("图标资源大小无效: %s", name)
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 2048 || cfg.Height > 2048 {
			return fmt.Errorf("PNG 图标无效: %s", name)
		}
		return nil
	case ".svg":
		return validateSVG(raw)
	default:
		return fmt.Errorf("不支持的图标格式: %s", name)
	}
}

func validateSVG(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("SVG 不是 UTF-8")
	}
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"<!doctype", "<!entity", "<script", "<foreignobject", "javascript:", "data:text/html", "onload=", "onerror=", "onclick=", "@import", "expression("} {
		if strings.Contains(lower, forbidden) {
			return errors.New("SVG 包含不安全内容")
		}
	}
	for offset := 0; ; {
		idx := strings.Index(lower[offset:], "url(")
		if idx < 0 {
			break
		}
		offset += idx + len("url(")
		if rest := strings.TrimSpace(lower[offset:]); rest == "" || rest[0] != '#' {
			return errors.New("SVG 样式包含外部引用")
		}
	}
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	decoder.Strict = true
	depth := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("SVG XML 无效")
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if depth > 64 {
				return errors.New("SVG 结构过深")
			}
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "script", "foreignobject", "iframe", "object", "embed":
				return errors.New("SVG 元素不安全")
			}
			for _, attr := range t.Attr {
				key := strings.ToLower(attr.Name.Local)
				val := strings.ToLower(strings.TrimSpace(attr.Value))
				if strings.HasPrefix(key, "on") || strings.Contains(val, "javascript:") {
					return errors.New("SVG 属性不安全")
				}
				if key == "href" || strings.HasSuffix(key, ":href") {
					if val != "" && !strings.HasPrefix(val, "#") {
						return errors.New("SVG 不允许外部引用")
					}
				}
				if key == "style" {
					remaining := val
					for {
						idx := strings.Index(remaining, "url(")
						if idx < 0 {
							break
						}
						remaining = strings.TrimSpace(remaining[idx+4:])
						if !strings.HasPrefix(remaining, "#") {
							return errors.New("SVG 样式包含外部引用")
						}
					}
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func VerifyPackageFile(path string, expectedSize int64, expectedSHA256 string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return fmt.Errorf("插件包大小不匹配: 实际 %d，期望 %d", info.Size(), expectedSize)
	}
	expected := normalizeSHA256(expectedSHA256)
	if expected != "" {
		actual, err := fileDigest(path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(actual, expected) {
			return errors.New("插件包 SHA-256 不匹配")
		}
	}
	return nil
}

func normalizeSHA256(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	return strings.TrimPrefix(v, "sha256:")
}

func cleanArchiveName(name string, isDir bool) (string, bool) {
	if !utf8.ValidString(name) || strings.ContainsAny(name, "\x00\r\n") {
		return "", false
	}
	if strings.TrimSpace(name) != name {
		return "", false
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if isDir {
		name = strings.TrimSuffix(name, "/")
	}
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, ":") || strings.Contains(name, "//") {
		return "", false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || reservedWindowsName(part) {
			return "", false
		}
	}
	return name, true
}

func reservedWindowsName(part string) bool {
	base := part
	if idx := strings.IndexByte(base, '.'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.ToUpper(strings.TrimSpace(base))
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

func decodePublicKey(text string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("插件发布者公钥格式无效")
	}
	return ed25519.PublicKey(raw), nil
}

func decodePrivateKey(text string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, errors.New("插件私钥格式无效")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, errors.New("插件私钥长度无效")
	}
}

// GenerateKeyPair returns base64 encoded Ed25519 public and private keys.
func GenerateKeyPair() (publicKey, privateKey string, err error) {
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(private), nil
}

// SignPackageDirectory signs dir and writes a deterministic .mterm-plugin.
// The first key is the package's publisher key. Additional keys countersign a
// key rotation, where the primary key is the new key and the first counter key
// is the previously pinned key.
func SignPackageDirectory(dir, output string, privateKeys ...string) error {
	if len(privateKeys) == 0 {
		return errors.New("缺少插件签名私钥")
	}
	if len(privateKeys) > maxCounterSignatures+1 {
		return errors.New("插件签名私钥数量超过上限")
	}
	keys := make([]ed25519.PrivateKey, 0, len(privateKeys))
	for _, raw := range privateKeys {
		key, err := decodePrivateKey(raw)
		if err != nil {
			return err
		}
		keys = append(keys, key)
	}
	files := map[string][]byte{}
	manifestRaw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	if len(manifestRaw) > maxPackageManifest {
		return errors.New("Manifest 超过上限")
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return err
	}
	if err := plugin.ValidateManifest(manifest, manifest.Target); err != nil {
		return err
	}
	count := 0
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		count++
		if count > maxPackageFiles {
			return errors.New("插件包文件数量超过上限")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("插件源目录包含非普通文件: %s", path)
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		clean, safe := cleanArchiveName(rel, false)
		if !safe || clean != rel {
			return fmt.Errorf("插件源文件路径无效: %s", rel)
		}
		if strings.Count(rel, "/")+1 > maxPackageDepth {
			return fmt.Errorf("插件源文件层级过深: %s", rel)
		}
		limit := int64(maxPackageFileBytes)
		switch {
		case rel == "manifest.json":
			limit = maxPackageManifest
		case rel == "signature.json":
			return nil
		case strings.HasSuffix(rel, ".json"):
			limit = maxPackageJSON
		case strings.HasSuffix(strings.ToLower(rel), ".svg"), strings.HasSuffix(strings.ToLower(rel), ".png"):
			limit = maxPackageIcon
		case strings.EqualFold(rel, "README.md"), strings.EqualFold(rel, "LICENSE"):
			limit = maxPackageResource
		}
		if info.Size() > limit {
			return fmt.Errorf("插件源文件超过上限: %s", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		return err
	}
	if _, ok := files[manifest.Runtime.Binary]; !ok {
		return fmt.Errorf("插件源目录缺少运行文件: %s", manifest.Runtime.Binary)
	}
	if err := validatePackageResources(manifest, files); err != nil {
		return err
	}
	contentDigest, err := packageContentDigest(files)
	if err != nil {
		return err
	}
	primaryPub := keys[0].Public().(ed25519.PublicKey)
	sig := PackageSignature{
		APIVersion: plugin.APIVersion, PluginID: manifest.ID, Version: manifest.Version,
		Target: manifest.Target, ManifestDigest: plugin.ManifestDigest(manifestRaw),
		ContentDigest: contentDigest, PublicKey: base64.StdEncoding.EncodeToString(primaryPub),
	}
	sig.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(keys[0], packageStatement(sig, manifest)))
	for _, counter := range keys[1:] {
		counterPub := counter.Public().(ed25519.PublicKey)
		encoded := base64.StdEncoding.EncodeToString(counterPub)
		sig.Countersignatures = append(sig.Countersignatures, CounterSignature{
			PublicKey: encoded,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(counter, rotationStatement(sig, manifest, encoded))),
		})
	}
	sigData, err := json.MarshalIndent(sig, "", "  ")
	if err != nil {
		return err
	}
	files["signature.json"] = append(sigData, '\n')
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		header.SetMode(mode)
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := w.Write(files[name]); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	tmp := output + ".tmp-" + strconv.FormatInt(int64(buf.Len()), 10)
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, output); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
