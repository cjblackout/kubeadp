// Copyright Contributors to the kubeadp project

package tracker

import (
	"io"
	"strings"

	"golang.org/x/net/html"
)

// plainText converts HTML (or plain text) into readable plain text using the
// golang.org/x/net/html tokenizer. It preserves literal characters such as
// "a < b", drops script/style content, keeps line breaks for block elements,
// formats nested lists with indentation, and preserves whitespace inside <pre>.
func plainText(s string) string {
	if s == "" {
		return ""
	}
	z := html.NewTokenizer(strings.NewReader(s))
	var out strings.Builder

	skipDepth := 0
	preDepth := 0
	listDepth := 0

	ensureNewline := func() {
		if out.Len() == 0 {
			return
		}
		str := out.String()
		if !strings.HasSuffix(str, "\n") {
			out.WriteByte('\n')
		}
	}

	writeListPrefix := func() {
		ensureNewline()
		indent := listDepth - 1
		if indent < 0 {
			indent = 0
		}
		for i := 0; i < indent; i++ {
			out.WriteString("  ")
		}
		out.WriteString("- ")
	}

	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if z.Err() == io.EOF {
				break
			}
			break
		}

		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))

			switch tag {
			case "script", "style":
				if tt == html.StartTagToken {
					skipDepth++
				}
			case "br":
				if skipDepth == 0 {
					out.WriteByte('\n')
				}
			case "pre":
				if skipDepth == 0 {
					ensureNewline()
					if tt == html.StartTagToken {
						preDepth++
					}
				}
			case "ul", "ol":
				if skipDepth == 0 {
					ensureNewline()
					if tt == html.StartTagToken {
						listDepth++
					}
				}
			case "li":
				if skipDepth == 0 {
					writeListPrefix()
				}
			case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "tr", "hr":
				if skipDepth == 0 {
					ensureNewline()
				}
			}

		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))

			switch tag {
			case "script", "style":
				if skipDepth > 0 {
					skipDepth--
				}
			case "pre":
				if preDepth > 0 {
					preDepth--
				}
				if skipDepth == 0 {
					ensureNewline()
				}
			case "ul", "ol":
				if listDepth > 0 {
					listDepth--
				}
				if skipDepth == 0 {
					ensureNewline()
				}
			case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "tr", "li":
				if skipDepth == 0 {
					ensureNewline()
				}
			}

		case html.TextToken:
			if skipDepth > 0 {
				continue
			}
			txt := string(z.Text())
			if preDepth > 0 {
				out.WriteString(strings.ReplaceAll(txt, "\r\n", "\n"))
				continue
			}
			if strings.TrimSpace(txt) == "" {
				// Collapse pure inter-element whitespace to at most a single space
				// when not right after a newline or start of output.
				if out.Len() > 0 {
					cur := out.String()
					last := cur[len(cur)-1]
					if last != '\n' && last != ' ' && last != '\t' {
						out.WriteByte(' ')
					}
				}
				continue
			}
			normalized := collapseInlineWhitespace(txt)
			if out.Len() > 0 {
				cur := out.String()
				if cur[len(cur)-1] == '\n' {
					normalized = strings.TrimLeft(normalized, " ")
				}
			}
			out.WriteString(normalized)
		}
	}

	result := strings.ReplaceAll(out.String(), "\r\n", "\n")
	result = multiSpaceRe.ReplaceAllString(result, "\n")
	result = multiNewlineRe.ReplaceAllString(result, "\n\n")
	return strings.TrimSpace(result)
}

func collapseInlineWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return b.String()
}
