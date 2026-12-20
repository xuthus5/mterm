// Package pane names the terminal panes inside one tab. A tab's first
// pane keeps the tab key, so existing session state and records stay
// compatible; extra panes get a stable suffix.
package pane

import "strings"

const separator = "#pane."

// Key returns the state key for pane index in tabKey.
func Key(tabKey string, index int) string {
	if index <= 0 {
		return tabKey
	}
	return tabKey + separator + itoa(index)
}

// Parse returns the tab key and pane index encoded in key.
func Parse(key string) (tabKey string, index int) {
	if i := strings.LastIndex(key, separator); i >= 0 {
		tabKey, index = key[:i], atoi(key[i+len(separator):])
		if tabKey != "" && index > 0 {
			return tabKey, index
		}
	}
	return key, 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}
