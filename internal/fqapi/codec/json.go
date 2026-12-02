package codec

import (
	"encoding/json"
	"strconv"
	"strings"
)

// FlexString 兼容 JSON 中的字符串或数字字段。
type FlexString string

func (s *FlexString) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = FlexString(v)
		return nil
	}
	*s = FlexString(strings.TrimSpace(string(b)))
	return nil
}

// FlexInt 兼容 JSON 中的整数或数字字符串字段。
type FlexInt int

func (n *FlexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	if v, err := strconv.Atoi(s); err == nil {
		*n = FlexInt(v)
	}
	return nil
}

// FlexBool 兼容 JSON 中的布尔、0/1 或字符串布尔字段。
type FlexBool bool

func (b *FlexBool) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	*b = FlexBool(s == "true" || s == "1")
	return nil
}

// StripControlChars 移除 JSON 响应中可能夹杂的非法控制字符（保留 \t \n \r）。
func StripControlChars(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c <= 0x08 || c == 0x0B || c == 0x0C || (c >= 0x0E && c <= 0x1F) || c == 0x7F {
			continue
		}
		out = append(out, c)
	}
	return out
}
