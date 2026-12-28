package notepad

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// FormatXML pretty-prints XML with 2-space indentation while validating tag structure.
func FormatXML(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("XML 内容为空")
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	enc.Indent("", "  ")

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if cd, ok := tok.(xml.CharData); ok {
			if strings.TrimSpace(string(cd)) == "" {
				continue
			}
		}
		if err := enc.EncodeToken(tok); err != nil {
			return "", err
		}
	}
	if err := enc.Flush(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// MinifyXML removes inter-tag whitespace from valid XML.
func MinifyXML(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("XML 内容为空")
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if cd, ok := tok.(xml.CharData); ok {
			if strings.TrimSpace(string(cd)) == "" {
				continue
			}
		}
		if err := enc.EncodeToken(tok); err != nil {
			return "", err
		}
	}
	if err := enc.Flush(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}
