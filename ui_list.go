package main

import s "github.com/egoist/mygo/style"

// 列表单元格统一样式。MyGo 中 NoWrap(true) 会覆盖 SingleLine(true)，
// 导致省略号与裁剪失效并画到相邻列；因此列表单元格必须关闭 NoWrap，
// 同时使用 SingleLine 与 Overflow(ClipX) 双重约束。
func listCellStyle(attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+3)
	all = append(all, attrs...)
	all = append(all, s.NoWrap(false), s.SingleLine(true), s.Overflow(s.ClipX))
	return s.Of(all...)
}

// listGrowStyle 约束弹性列容器可缩小到 0，避免内容把相邻列挤出。
func listGrowStyle(grow, maxWidth float32) s.Attr {
	attrs := []s.Attr{s.Grow(grow), s.MinWidth(0), s.NoShrink(false)}
	if maxWidth > 0 {
		attrs = append(attrs, s.MaxWidth(maxWidth))
	}
	return s.Of(attrs...)
}

func listGrowCellStyle(grow, maxWidth float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+1)
	all = append(all, listGrowStyle(grow, maxWidth))
	all = append(all, attrs...)
	return listCellStyle(all...)
}

func listFixedCellStyle(width float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, s.Width(width), s.NoShrink(true))
	all = append(all, attrs...)
	return listCellStyle(all...)
}

// listRowStyle 约束列表行及横向滚动内容不突破父容器，
// 配合单元格裁剪避免长文本覆盖相邻列。
func listRowStyle(attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, attrs...)
	all = append(all, s.MinWidth(0), s.Overflow(s.ClipX))
	return s.Of(all...)
}
