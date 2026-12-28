package plugins

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mterm/internal/domain/plugin"
)

const (
	maxMarketIndexBytes = 4 << 20
	maxMarketEntries    = 1000
)

type signedEnvelope struct {
	SchemaVersion int    `json:"schemaVersion"`
	Payload       string `json:"payload"`
	Signature     string `json:"signature"`
}

// SignMarketIndex verifies and signs a static market index. The signature
// covers the exact JSON payload bytes, which are embedded as base64 in a
// versioned envelope. This avoids JSON canonicalization ambiguity across
// generators and languages.
func SignMarketIndex(index plugin.MarketIndex, privateKey string) ([]byte, error) {
	if index.SchemaVersion == 0 {
		index.SchemaVersion = plugin.MarketSchema
	}
	payload, err := json.Marshal(index)
	if err != nil {
		return nil, err
	}
	if _, err := VerifyMarketIndexPayload(payload, ""); err != nil {
		return nil, err
	}
	key, err := decodePrivateKey(privateKey)
	if err != nil {
		return nil, err
	}
	envelope := signedEnvelope{
		SchemaVersion: plugin.MarketSchema,
		Payload:       base64.StdEncoding.EncodeToString(payload),
		Signature:     base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload)),
	}
	return json.MarshalIndent(envelope, "", "  ")
}

// VerifyMarketIndex verifies a signed static index against a pinned source key
// and then validates every field before it can enter the catalog.
func VerifyMarketIndex(raw []byte, expectedKey string) (plugin.MarketIndex, error) {
	if len(raw) == 0 || len(raw) > maxMarketIndexBytes || !utf8.Valid(raw) {
		return plugin.MarketIndex{}, errors.New("插件市场索引无效或超过大小上限")
	}
	var envelope signedEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return plugin.MarketIndex{}, fmt.Errorf("解析插件市场索引: %w", err)
	}
	if envelope.SchemaVersion != plugin.MarketSchema {
		return plugin.MarketIndex{}, fmt.Errorf("不支持的插件市场索引版本: %d", envelope.SchemaVersion)
	}
	payload, err := base64.StdEncoding.DecodeString(envelope.Payload)
	if err != nil || len(payload) == 0 || len(payload) > maxMarketIndexBytes {
		return plugin.MarketIndex{}, errors.New("插件市场索引负载无效")
	}
	signature, err := decodeSignature(envelope.Signature)
	if err != nil {
		return plugin.MarketIndex{}, errors.New("插件市场索引缺少合法签名")
	}
	if expectedKey == "" {
		return plugin.MarketIndex{}, errors.New("插件市场索引缺少固定源公钥")
	}
	key, err := decodePublicKey(expectedKey)
	if err != nil {
		return plugin.MarketIndex{}, errors.New("插件市场源公钥无效")
	}
	if !ed25519.Verify(key, payload, signature) {
		return plugin.MarketIndex{}, errors.New("插件市场索引签名验证失败")
	}
	return VerifyMarketIndexPayload(payload, expectedKey)
}

func VerifyMarketIndexPayload(payload []byte, expectedKey string) (plugin.MarketIndex, error) {
	var index plugin.MarketIndex
	if err := json.Unmarshal(payload, &index); err != nil {
		return plugin.MarketIndex{}, fmt.Errorf("解析插件市场索引负载: %w", err)
	}
	if err := validateMarketIndex(index); err != nil {
		return plugin.MarketIndex{}, err
	}
	_ = expectedKey
	return index, nil
}

func validateMarketIndex(index plugin.MarketIndex) error {
	if index.SchemaVersion != plugin.MarketSchema {
		return fmt.Errorf("不支持的插件市场 schemaVersion: %d", index.SchemaVersion)
	}
	if !validSimpleID(index.SourceID) {
		return errors.New("插件市场源 ID 无效")
	}
	if index.GeneratedAt != "" {
		if _, err := time.Parse(time.RFC3339, index.GeneratedAt); err != nil {
			return errors.New("插件市场索引时间无效")
		}
	}
	if len(index.Entries) > maxMarketEntries {
		return errors.New("插件市场索引条目过多")
	}
	seen := map[string]bool{}
	for _, entry := range index.Entries {
		if !validPluginID(entry.ID) || seen[entry.ID] {
			return fmt.Errorf("插件市场条目 ID 无效或重复: %s", entry.ID)
		}
		seen[entry.ID] = true
		if err := validateMarketText("插件名称", entry.Name, 80, true); err != nil {
			return err
		}
		if err := validateMarketText("插件摘要", entry.Summary, 500, false); err != nil {
			return err
		}
		if err := validateMarketText("插件更新说明", entry.Notes, 32<<10, false); err != nil {
			return err
		}
		if err := validateMarketText("发布者", entry.Publisher, 80, false); err != nil {
			return err
		}
		if err := validateMarketText("插件分类", entry.Category, 40, false); err != nil {
			return err
		}
		if _, err := plugin.ParseVersion(entry.Version); err != nil {
			return fmt.Errorf("插件市场条目版本无效: %s", entry.Version)
		}
		if _, err := decodePublicKey(entry.PublisherKey); err != nil {
			return fmt.Errorf("插件市场条目发布者公钥无效: %s", entry.ID)
		}
		if _, err := plugin.NormalizePermissions(entry.Permissions); err != nil {
			return err
		}
		if entry.Homepage != "" {
			if _, err := validateMarketURL(entry.Homepage); err != nil {
				return fmt.Errorf("插件主页无效: %s", entry.ID)
			}
		}
		if entry.Icon != "" {
			if len(entry.Icon) > 512 || strings.ContainsFunc(entry.Icon, unicode.IsControl) {
				return fmt.Errorf("插件图标无效: %s", entry.ID)
			}
			if !safeMarketRelativePath(entry.Icon) {
				if _, err := validateMarketURL(entry.Icon); err != nil {
					return fmt.Errorf("插件图标无效: %s", entry.ID)
				}
			}
		}
		if len(entry.Targets) == 0 || len(entry.Targets) > 12 {
			return fmt.Errorf("插件市场条目目标平台无效: %s", entry.ID)
		}
		targetSet := map[string]bool{}
		for _, target := range entry.Targets {
			if !validMarketTarget(target) || targetSet[target] {
				return fmt.Errorf("插件市场条目目标平台无效: %s", entry.ID)
			}
			targetSet[target] = true
		}
		if len(entry.Artifacts) == 0 || len(entry.Artifacts) > 12 {
			return fmt.Errorf("插件市场条目缺少当前平台产物: %s", entry.ID)
		}
		artifactTargets := map[string]bool{}
		for _, artifact := range entry.Artifacts {
			if !validMarketTarget(artifact.Target) || artifactTargets[artifact.Target] || !targetSet[artifact.Target] {
				return fmt.Errorf("插件市场条目产物平台无效: %s", entry.ID)
			}
			artifactTargets[artifact.Target] = true
			if artifact.Size <= 0 || artifact.Size > maxPackageBytes {
				return fmt.Errorf("插件市场条目产物体积无效: %s", entry.ID)
			}
			digest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(artifact.SHA256)), "sha256:")
			if len(digest) != 64 {
				return fmt.Errorf("插件市场条目产物 SHA-256 无效: %s", entry.ID)
			}
			if _, err := hex.DecodeString(digest); err != nil {
				return fmt.Errorf("插件市场条目产物 SHA-256 无效: %s", entry.ID)
			}
			if artifact.URL != "" {
				if _, err := validateMarketURL(artifact.URL); err != nil {
					return fmt.Errorf("插件市场条目产物 URL 无效: %s", entry.ID)
				}
			} else if artifact.File != "" {
				if !safeMarketRelativePath(artifact.File) {
					return fmt.Errorf("插件市场条目产物文件路径无效: %s", entry.ID)
				}
			} else {
				return fmt.Errorf("插件市场条目产物缺少地址: %s", entry.ID)
			}
		}
	}
	return nil
}

func validateMarketText(label, value string, maxRunes int, required bool) error {
	if strings.TrimSpace(value) == "" {
		if required {
			return fmt.Errorf("%s不能为空", label)
		}
		return nil
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s长度无效", label)
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("%s包含控制字符", label)
		}
	}
	return nil
}

func validateMarketURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("URL 无效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("仅允许 HTTPS URL")
	}
	return u.String(), nil
}

func safeMarketRelativePath(path string) bool {
	if path == "" || strings.TrimSpace(path) != path || strings.HasPrefix(path, "/") || strings.Contains(path, "\\") ||
		strings.Contains(path, ":") || len(path) > 512 || strings.ContainsFunc(path, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || reservedWindowsName(part) {
			return false
		}
	}
	return true
}

func validSimpleID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && i > 0) || (i > 0 && (r == '-' || r == '.' || r == '_')) {
			continue
		}
		return false
	}
	return true
}

func validPluginID(id string) bool {
	if id == "" || len(id) > 96 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	hasSeparator := false
	for _, r := range id[1:] {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		if r == '.' || r == '-' {
			hasSeparator = true
			continue
		}
		return false
	}
	return hasSeparator && !strings.Contains(id, "..") && !strings.Contains(id, "--") && !strings.Contains(id, ".-") && !strings.Contains(id, "-.")
}

func validMarketTarget(target string) bool {
	switch target {
	case "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64", "darwin-amd64", "darwin-arm64":
		return true
	default:
		return false
	}
}
