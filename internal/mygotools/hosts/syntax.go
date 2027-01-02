package hostsui

import (
	"strings"

	hostsservice "fancun/internal/hosts"

	"github.com/egoist/mygo/ui/syntax"
)

const (
	markerFancunStart = "# ================= FANCUN HOSTS START ================="
	markerFancunEnd   = "# ================= FANCUN HOSTS END ================="
	markerLegacyStart = "# ================= X-TOOLS HOSTS START ================="
	markerLegacyEnd   = "# ================= X-TOOLS HOSTS END ================="
	markerProfilePref = "# --- Profile:"
)

var cachedHostsLang = &syntax.Language{
	Name:        "hosts",
	Filenames:   []string{"hosts"},
	LineComment: "#",
	WordChars:   ".-:%",
	TabSize:     4,
	Tokenizer:   hostsTokenizer{},
}

func hostsLanguage() *syntax.Language {
	return cachedHostsLang
}

type hostsTokenizer struct{}

func (hostsTokenizer) Tokenize(line string, state uint64, tokens []syntax.Token) ([]syntax.Token, uint64) {
	n := len(line)
	if n == 0 {
		return tokens, 0
	}

	trimmed := strings.TrimSpace(line)
	if isManagedMarkerLine(trimmed) {
		return append(tokens, syntax.Token{End: n, Kind: syntax.TokenMeta}), 0
	}

	commentStart := strings.IndexByte(line, '#')
	codeEnd := n
	if commentStart >= 0 {
		codeEnd = commentStart
	}

	pos := 0
	tokIndex := 0
	for pos < codeEnd {
		wsEnd := pos
		for wsEnd < codeEnd && (line[wsEnd] == ' ' || line[wsEnd] == '\t' || line[wsEnd] == '\r') {
			wsEnd++
		}
		if wsEnd > pos {
			tokens = append(tokens, syntax.Token{End: wsEnd, Kind: syntax.TokenText})
			pos = wsEnd
		}
		if pos >= codeEnd {
			break
		}

		tokEnd := pos
		for tokEnd < codeEnd && line[tokEnd] != ' ' && line[tokEnd] != '\t' && line[tokEnd] != '\r' {
			tokEnd++
		}
		word := line[pos:tokEnd]
		var kind syntax.TokenKind
		if tokIndex == 0 {
			if _, _, ok := hostsservice.ParseHostIP(word); ok {
				kind = syntax.TokenNumber
			} else {
				kind = syntax.TokenInvalid
			}
		} else {
			kind = syntax.TokenType
		}
		tokens = append(tokens, syntax.Token{End: tokEnd, Kind: kind})
		pos = tokEnd
		tokIndex++
	}

	if commentStart >= 0 {
		tokens = append(tokens, syntax.Token{End: n, Kind: syntax.TokenComment})
	}
	return tokens, 0
}

func isManagedMarkerLine(trimmed string) bool {
	return trimmed == markerFancunStart ||
		trimmed == markerFancunEnd ||
		trimmed == markerLegacyStart ||
		trimmed == markerLegacyEnd ||
		strings.HasPrefix(trimmed, markerProfilePref)
}
