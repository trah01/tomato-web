package data

import _ "embed"

// DefaultFontMap 内置默认字体映射表，供桌面版或未挂载外部 data 目录时兜底使用。
//
//go:embed font_map.json
var DefaultFontMap []byte
