package notepad

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

func qualifyRawXMLName(name xml.Name) xml.Name {
	if name.Space == "" {
		return name
	}
	return xml.Name{Local: name.Space + ":" + name.Local}
}

func formatXMLWithIndent(raw, indent string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("XML 内容为空")
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	if indent != "" {
		enc.Indent("", indent)
	}

	var stack []string
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := qualifyRawXMLName(t.Name)
			attrs := make([]xml.Attr, len(t.Attr))
			for i, a := range t.Attr {
				attrs[i] = xml.Attr{
					Name:  qualifyRawXMLName(a.Name),
					Value: a.Value,
				}
			}
			stack = append(stack, name.Local)
			tok = xml.StartElement{Name: name, Attr: attrs}
		case xml.EndElement:
			name := qualifyRawXMLName(t.Name)
			if len(stack) == 0 {
				return "", fmt.Errorf("XML 出现多余的结束标签 </%s>", name.Local)
			}
			top := stack[len(stack)-1]
			if top != name.Local {
				return "", fmt.Errorf("XML 标签不匹配: 期望 </%s>，实际 </%s>", top, name.Local)
			}
			stack = stack[:len(stack)-1]
			tok = xml.EndElement{Name: name}
		case xml.CharData:
			if strings.TrimSpace(string(t)) == "" {
				continue
			}
		}
		if err := enc.EncodeToken(tok); err != nil {
			return "", err
		}
	}
	if len(stack) > 0 {
		return "", fmt.Errorf("XML 存在未闭合标签 <%s>", stack[len(stack)-1])
	}
	if err := enc.Flush(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// FormatXML pretty-prints XML with 2-space indentation while validating tag structure
// and preserving XML namespace prefixes (e.g. ns:tag, xmlns:ns=...).
func FormatXML(raw string) (string, error) {
	return formatXMLWithIndent(raw, "  ")
}

// MinifyXML removes inter-tag whitespace from valid XML while preserving namespace prefixes.
func MinifyXML(raw string) (string, error) {
	return formatXMLWithIndent(raw, "")
}
