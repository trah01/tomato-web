package codec

import (
	"regexp"
	"strings"
)

var (
	reTags     = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`[ \t\p{Zs}]+`)
	rePGCVoice = regexp.MustCompile(`\{!--\s*PGC_VOICE:.*?--\}`)
	reFmAsr    = regexp.MustCompile(`(?s)<[^>]*novel-fm-asr[^>]*>.*?</[^>]+>`)
)

// CleanContent 把章节 HTML 清洗成纯文本段落。
func CleanContent(html string) string {
	s := reFmAsr.ReplaceAllString(html, "")
	s = rePGCVoice.ReplaceAllString(s, "")
	for _, tag := range []string{"</p>", "</div>", "<br>", "<br/>", "<br />"} {
		s = strings.ReplaceAll(s, tag, "\n")
	}
	s = reTags.ReplaceAllString(s, "")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`).Replace(s)
	s = reSpaces.ReplaceAllString(s, "")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n\n")
}

// StripTitlePrefix 去掉正文开头重复的章节标题。
func StripTitlePrefix(title, content string) string {
	want := strings.Join(strings.Fields(title), "")
	if want == "" || content == "" {
		return content
	}
	ti := 0
	i := 0
	for ; i < len(content) && ti < len(want); i++ {
		c := content[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if c != want[ti] {
			return content
		}
		ti++
	}
	if ti < len(want) {
		return content
	}
	return strings.TrimLeft(content[i:], " \t\r\n\u3000\u00a0")
}
