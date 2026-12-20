// Package sessionimport reads bounded session CSV files and delegates pure
// parsing and mapping rules to domain/sessionimport.
package sessionimport

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"mterm/internal/application"
	domainimport "mterm/internal/domain/sessionimport"
)

// Adapter implements the application's session CSV reader port.
type Adapter struct{}

var _ application.SessionCSVPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) PreviewFile(path string) (domainimport.Preview, error) {
	records, err := ReadRecords(path)
	if err != nil {
		return domainimport.Preview{}, err
	}
	return domainimport.PreviewRecords(records), nil
}

func (Adapter) ParseFile(path string, mapping, defaults map[domainimport.Field]string) ([]domainimport.ParsedRow, error) {
	records, err := ReadRecords(path)
	if err != nil {
		return nil, err
	}
	return domainimport.ParseRecords(records, mapping, defaults)
}

// PreviewFile reads a bounded CSV and returns masked sample rows.
func PreviewFile(path string) (domainimport.Preview, error) { return Adapter{}.PreviewFile(path) }

// ParseFile applies field mapping and defaults to a CSV file.
func ParseFile(path string, mapping, defaults map[domainimport.Field]string) ([]domainimport.ParsedRow, error) {
	return Adapter{}.ParseFile(path, mapping, defaults)
}

// ReadRecords enforces file, encoding, header and row limits before parsing.
func ReadRecords(path string) ([][]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("CSV 不是普通文件")
	}
	if info.Size() > domainimport.MaxBytes {
		_ = file.Close()
		return nil, fmt.Errorf("CSV 超过 %d 字节限制", domainimport.MaxBytes)
	}
	content, readErr := io.ReadAll(io.LimitReader(file, domainimport.MaxBytes+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if len(content) > domainimport.MaxBytes {
		return nil, fmt.Errorf("CSV 超过 %d 字节限制", domainimport.MaxBytes)
	}
	if !utf8.Valid(content) {
		return nil, errors.New("CSV 不是有效的 UTF-8 文件")
	}
	reader := csv.NewReader(bufio.NewReader(strings.NewReader(strings.TrimPrefix(string(content), "\ufeff"))))
	reader.ReuseRecord = false
	var records [][]string
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("解析 CSV：%w", err)
		}
		records = append(records, record)
		if len(records) > domainimport.MaxRows+1 {
			return nil, fmt.Errorf("CSV 超过 %d 条数据行限制", domainimport.MaxRows)
		}
	}
	if len(records) == 0 {
		return nil, errors.New("CSV 为空")
	}
	seen := make(map[string]bool, len(records[0]))
	for i, header := range records[0] {
		records[0][i] = strings.TrimSpace(strings.TrimPrefix(header, "\ufeff"))
		if records[0][i] == "" {
			return nil, fmt.Errorf("CSV 第 %d 列表头为空", i+1)
		}
		normalized := domainimport.NormalizeHeader(records[0][i])
		if seen[normalized] {
			return nil, fmt.Errorf("CSV 表头重复：%s", records[0][i])
		}
		seen[normalized] = true
	}
	return records, nil
}
