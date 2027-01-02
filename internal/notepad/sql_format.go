package notepad

import (
	"errors"
	"strings"
	"unicode"
)

type sqlTokKind int

const (
	sqlTokWord sqlTokKind = iota
	sqlTokString
	sqlTokIdent
	sqlTokCommentLine
	sqlTokCommentBlock
	sqlTokSymbol
)

type sqlToken struct {
	kind sqlTokKind
	text string
}

var sqlKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "AND": true, "OR": true, "NOT": true,
	"IN": true, "IS": true, "NULL": true, "LIKE": true, "ILIKE": true, "BETWEEN": true,
	"EXISTS": true, "AS": true, "ON": true, "USING": true, "DISTINCT": true, "ALL": true,
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "FULL": true, "OUTER": true, "CROSS": true,
	"GROUP": true, "ORDER": true, "BY": true, "HAVING": true, "LIMIT": true, "OFFSET": true, "TOP": true,
	"ASC": true, "DESC": true, "NULLS": true, "FIRST": true, "LAST": true,
	"UNION": true, "INTERSECT": true, "EXCEPT": true, "WITH": true, "RECURSIVE": true,
	"INSERT": true, "INTO": true, "VALUES": true, "UPDATE": true, "SET": true, "DELETE": true,
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true, "REPLACE": true, "MERGE": true,
	"TABLE": true, "INDEX": true, "VIEW": true, "DATABASE": true, "SCHEMA": true, "TRIGGER": true,
	"IF": true, "ELSE": true, "ELSIF": true, "CASE": true, "WHEN": true, "THEN": true, "END": true,
	"PRIMARY": true, "FOREIGN": true, "KEY": true, "REFERENCES": true, "UNIQUE": true, "CHECK": true,
	"DEFAULT": true, "AUTO_INCREMENT": true, "AUTOINCREMENT": true, "CONSTRAINT": true, "ADD": true, "COLUMN": true,
	"TRUE": true, "FALSE": true, "BEGIN": true, "COMMIT": true, "ROLLBACK": true, "TRANSACTION": true,
	"EXPLAIN": true, "ANALYZE": true, "SHOW": true, "DESCRIBE": true, "USE": true,
	"COUNT": true, "SUM": true, "AVG": true, "MIN": true, "MAX": true, "COALESCE": true, "CAST": true, "IFNULL": true,
	"OVER": true, "PARTITION": true, "WINDOW": true, "RETURNING": true, "CONFLICT": true, "DO": true, "NOTHING": true,
}

func IsSQLKeyword(word string) bool {
	return sqlKeywords[strings.ToUpper(word)]
}

func tokenizeSQL(src string) []sqlToken {
	var out []sqlToken
	n := len(src)
	i := 0
	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		// Line comment -- ...
		if c == '-' && i+1 < n && src[i+1] == '-' {
			start := i
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			out = append(out, sqlToken{kind: sqlTokCommentLine, text: strings.TrimRight(src[start:i], "\r")})
			continue
		}
		// Block comment /* ... */
		if c == '/' && i+1 < n && src[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			out = append(out, sqlToken{kind: sqlTokCommentBlock, text: src[start:i]})
			continue
		}
		// Single-quoted string literal ('...' with '' or \' escapes)
		if c == '\'' {
			start := i
			i++
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '\'' {
					i++
					if i < n && src[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			out = append(out, sqlToken{kind: sqlTokString, text: src[start:i]})
			continue
		}
		// Quoted / backtick / bracket identifier
		if c == '`' || c == '"' {
			quote := c
			start := i
			i++
			for i < n {
				if src[i] == quote {
					i++
					if i < n && src[i] == quote {
						i++
						continue
					}
					break
				}
				i++
			}
			out = append(out, sqlToken{kind: sqlTokIdent, text: src[start:i]})
			continue
		}
		if c == '[' {
			start := i
			i++
			for i < n && src[i] != ']' {
				i++
			}
			if i < n {
				i++
			}
			out = append(out, sqlToken{kind: sqlTokIdent, text: src[start:i]})
			continue
		}
		// Multi-char operators (check 3-byte operators before 2-byte operators)
		if i+2 < n {
			three := src[i : i+3]
			if three == "->>" || three == "#>>" {
				out = append(out, sqlToken{kind: sqlTokSymbol, text: three})
				i += 3
				continue
			}
		}
		if i+1 < n {
			two := src[i : i+2]
			if two == "<=" || two == ">=" || two == "<>" || two == "!=" || two == "||" || two == "::" || two == "->" || two == "#>" || two == "@>" || two == "<@" {
				out = append(out, sqlToken{kind: sqlTokSymbol, text: two})
				i += 2
				continue
			}
		}
		// Word / number
		if isSQLWordChar(c) {
			start := i
			i++
			for i < n && isSQLWordChar(src[i]) {
				i++
			}
			out = append(out, sqlToken{kind: sqlTokWord, text: src[start:i]})
			continue
		}
		out = append(out, sqlToken{kind: sqlTokSymbol, text: src[i : i+1]})
		i++
	}
	return out
}

func isSQLWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$' || b >= 0x80
}

// FormatSQL formats SQL statements with uppercase keywords and clean clause indentation,
// preserving strings, identifiers, and comments losslessly.
func FormatSQL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("SQL 内容为空")
	}
	toks := tokenizeSQL(raw)
	if len(toks) == 0 {
		return "", errors.New("SQL 内容为空")
	}

	var b strings.Builder
	b.Grow(len(raw) + len(raw)/4)
	indent := 0
	atLineStart := true
	pendingIndent := 0
	pendingSpace := false
	prevKind := sqlTokSymbol
	prevText := ""

	flushPrefix := func() {
		if atLineStart {
			for k := 0; k < pendingIndent; k++ {
				b.WriteString("  ")
			}
			pendingIndent = 0
			pendingSpace = false
			atLineStart = false
			return
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
	}
	newline := func(extra int) {
		pendingSpace = false
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		n := indent + extra
		if n < 0 {
			n = 0
		}
		pendingIndent = n
		atLineStart = true
	}

	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		upper := ""
		if tok.kind == sqlTokWord {
			upper = strings.ToUpper(tok.text)
		}

		// Multi-word major clauses
		if tok.kind == sqlTokWord {
			nextUpper := ""
			if i+1 < len(toks) && toks[i+1].kind == sqlTokWord {
				nextUpper = strings.ToUpper(toks[i+1].text)
			}
			if (upper == "GROUP" || upper == "ORDER" || upper == "PARTITION") && nextUpper == "BY" {
				if !atLineStart {
					newline(0)
				}
				flushPrefix()
				b.WriteString(upper)
				b.WriteByte(' ')
				b.WriteString(nextUpper)
				prevKind = sqlTokWord
				prevText = nextUpper
				i++
				continue
			}
			if (upper == "LEFT" || upper == "RIGHT" || upper == "INNER" || upper == "FULL" || upper == "CROSS") && (nextUpper == "JOIN" || nextUpper == "OUTER") {
				if !atLineStart {
					newline(0)
				}
				flushPrefix()
				b.WriteString(upper)
				b.WriteByte(' ')
				b.WriteString(nextUpper)
				i++
				if nextUpper == "OUTER" && i+1 < len(toks) && toks[i+1].kind == sqlTokWord && strings.EqualFold(toks[i+1].text, "JOIN") {
					b.WriteString(" JOIN")
					i++
				}
				prevKind = sqlTokWord
				prevText = "JOIN"
				continue
			}
			if upper == "UNION" && nextUpper == "ALL" {
				newline(0)
				flushPrefix()
				b.WriteString("UNION ALL")
				newline(0)
				prevKind = sqlTokWord
				prevText = "ALL"
				i++
				continue
			}
			if (upper == "INSERT" && nextUpper == "INTO") || (upper == "DELETE" && nextUpper == "FROM") {
				if !atLineStart {
					newline(0)
				}
				flushPrefix()
				b.WriteString(upper)
				b.WriteByte(' ')
				b.WriteString(nextUpper)
				prevKind = sqlTokWord
				prevText = nextUpper
				i++
				continue
			}
		}

		switch tok.kind {
		case sqlTokCommentLine:
			if !atLineStart {
				pendingSpace = true
			}
			flushPrefix()
			b.WriteString(tok.text)
			newline(0)
			prevKind = tok.kind
			prevText = tok.text
			continue

		case sqlTokCommentBlock:
			if !atLineStart {
				pendingSpace = true
			}
			flushPrefix()
			b.WriteString(tok.text)
			prevKind = tok.kind
			prevText = tok.text
			continue

		case sqlTokSymbol:
			switch tok.text {
			case ";":
				pendingSpace = false
				flushPrefix()
				b.WriteByte(';')
				if i+1 < len(toks) {
					b.WriteByte('\n')
					newline(0)
				}
				prevKind = tok.kind
				prevText = ";"
				continue
			case ",":
				pendingSpace = false
				flushPrefix()
				b.WriteByte(',')
				if indent == 0 {
					newline(1)
				} else {
					pendingSpace = true
				}
				prevKind = tok.kind
				prevText = ","
				continue
			case "(":
				if !atLineStart && prevText != "(" && prevText != "." && prevKind != sqlTokWord {
					pendingSpace = true
				} else if !atLineStart && prevKind == sqlTokWord && IsSQLKeyword(prevText) && !isSQLFunctionKeyword(prevText) {
					pendingSpace = true
				}
				flushPrefix()
				b.WriteByte('(')
				indent++
				prevKind = tok.kind
				prevText = "("
				continue
			case ")":
				if indent > 0 {
					indent--
				}
				pendingSpace = false
				flushPrefix()
				b.WriteByte(')')
				prevKind = tok.kind
				prevText = ")"
				continue
			case ".":
				pendingSpace = false
				flushPrefix()
				b.WriteByte('.')
				prevKind = tok.kind
				prevText = "."
				continue
			default:
				if !atLineStart && prevText != "(" && prevText != "." {
					pendingSpace = true
				}
				flushPrefix()
				b.WriteString(tok.text)
				prevKind = tok.kind
				prevText = tok.text
				continue
			}

		case sqlTokWord:
			switch upper {
			case "SELECT", "FROM", "WHERE", "HAVING", "LIMIT", "OFFSET", "VALUES", "SET", "JOIN", "UNION", "WITH", "UPDATE", "RETURNING":
				if !atLineStart {
					newline(0)
				}
				flushPrefix()
				b.WriteString(upper)
				prevKind = sqlTokWord
				prevText = upper
				continue
			case "AND", "OR", "ON":
				if !atLineStart {
					newline(1)
				}
				flushPrefix()
				b.WriteString(upper)
				prevKind = sqlTokWord
				prevText = upper
				continue
			}

			outText := tok.text
			if IsSQLKeyword(tok.text) {
				outText = upper
			}
			if !atLineStart && prevText != "(" && prevText != "." && prevText != "::" {
				pendingSpace = true
			}
			flushPrefix()
			b.WriteString(outText)
			prevKind = sqlTokWord
			prevText = outText

		default:
			if !atLineStart && prevText != "(" && prevText != "." && prevText != "::" {
				pendingSpace = true
			}
			flushPrefix()
			b.WriteString(tok.text)
			prevKind = tok.kind
			prevText = tok.text
		}
	}

	return strings.TrimSpace(b.String()), nil
}

// MinifySQL compacts SQL into a minimal whitespace representation while preserving strings & comments.
func MinifySQL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("SQL 内容为空")
	}
	toks := tokenizeSQL(raw)
	if len(toks) == 0 {
		return "", errors.New("SQL 内容为空")
	}

	var b strings.Builder
	b.Grow(len(raw))
	var lastByte byte
	prevKind := sqlTokSymbol
	prevText := ""
	for _, tok := range toks {
		if tok.kind == sqlTokCommentLine {
			if b.Len() > 0 && lastByte != '\n' {
				b.WriteByte(' ')
			}
			b.WriteString(tok.text)
			b.WriteByte('\n')
			lastByte = '\n'
			prevKind = tok.kind
			prevText = tok.text
			continue
		}
		needSpace := b.Len() > 0 && lastByte != '\n' &&
			tok.text != "," && tok.text != ";" && tok.text != ")" && tok.text != "." && tok.text != "::" &&
			prevText != "(" && prevText != "." && prevText != "::"
		if tok.text == "(" && prevKind == sqlTokWord && !IsSQLKeyword(prevText) {
			needSpace = false
		}
		if needSpace {
			b.WriteByte(' ')
		}
		b.WriteString(tok.text)
		if len(tok.text) > 0 {
			lastByte = tok.text[len(tok.text)-1]
		}
		prevKind = tok.kind
		prevText = tok.text
	}
	return strings.TrimSpace(b.String()), nil
}

func isSQLFunctionKeyword(upper string) bool {
	switch upper {
	case "COUNT", "SUM", "AVG", "MIN", "MAX", "COALESCE", "CAST", "IF", "IFNULL":
		return true
	default:
		return false
	}
}

// LooksLikeSQL performs a lightweight heuristic check on trimmed text.
func LooksLikeSQL(s string) bool {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) < 2 {
		return false
	}
	first := strings.ToUpper(strings.TrimLeftFunc(fields[0], func(r rune) bool { return !unicode.IsLetter(r) }))
	switch first {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "ALTER", "DROP", "WITH", "EXPLAIN":
		return true
	default:
		return false
	}
}
