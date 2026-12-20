// Package domain defines sentinel errors shared by the inner layers.
package domain

import "errors"

var (
	ErrNotFound     = errors.New("记录不存在")
	ErrConflict     = errors.New("记录冲突")
	ErrCorrupt      = errors.New("数据损坏")
	ErrFutureSchema = errors.New("数据库由更高版本的 mterm 创建")
	ErrClosed       = errors.New("存储已关闭")
	ErrValidation   = errors.New("参数无效")
	ErrUnavailable  = errors.New("功能不可用")
	ErrDefaultGroup = errors.New("默认分组不能删除")
)
