package notepad

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type JSONKind string

const (
	JSONObject JSONKind = "object"
	JSONArray  JSONKind = "array"
	JSONString JSONKind = "string"
	JSONNumber JSONKind = "number"
	JSONBool   JSONKind = "bool"
	JSONNull   JSONKind = "null"
)

// JSONNode represents a lossless parsed JSON AST node suitable for interactive folding/unfolding.
type JSONNode struct {
	Path     string
	Key      string
	Kind     JSONKind
	RawValue string
	Children []*JSONNode
}

func (n *JSONNode) IsContainer() bool {
	return n != nil && (n.Kind == JSONObject || n.Kind == JSONArray)
}

func (n *JSONNode) CollapsedSummary() string {
	if n == nil {
		return ""
	}
	switch n.Kind {
	case JSONObject:
		if len(n.Children) == 0 {
			return "{}"
		}
		return fmt.Sprintf("{ %d 项 }", len(n.Children))
	case JSONArray:
		if len(n.Children) == 0 {
			return "[]"
		}
		return fmt.Sprintf("[ %d 项 ]", len(n.Children))
	default:
		return n.RawValue
	}
}

// FormatJSONLossless pretty-prints JSON with 2-space indentation without losing precision on big numbers.
func FormatJSONLossless(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("JSON 内容为空")
	}
	v := jsontext.Value(trimmed)
	if err := v.Indent(jsontext.WithIndent("  ")); err != nil {
		return "", err
	}
	return string(v), nil
}

// MinifyJSONLossless compacts JSON onto a single line without losing precision on big numbers.
func MinifyJSONLossless(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("JSON 内容为空")
	}
	v := jsontext.Value(trimmed)
	if err := v.Compact(); err != nil {
		return "", err
	}
	return string(v), nil
}

// ParseJSONTree parses raw JSON into a lossless tree preserving exact number literals.
func ParseJSONTree(raw string) (*JSONNode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("JSON 内容为空")
	}
	dec := jsontext.NewDecoder(strings.NewReader(trimmed))
	root, err := parseJSONNode(dec, "$", "")
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		if err == nil {
			return nil, errors.New("JSON 末尾存在多余内容")
		}
		return nil, err
	}
	return root, nil
}

func parseJSONNode(dec *jsontext.Decoder, path, key string) (*JSONNode, error) {
	kind := dec.PeekKind()
	switch kind {
	case '{':
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		node := &JSONNode{Path: path, Key: key, Kind: JSONObject}
		for dec.PeekKind() != '}' {
			keyTok, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			childKey := keyTok.String()
			childPath := formatJSONChildPath(path, childKey)
			child, err := parseJSONNode(dec, childPath, childKey)
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, child)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return node, nil

	case '[':
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		node := &JSONNode{Path: path, Key: key, Kind: JSONArray}
		idx := 0
		for dec.PeekKind() != ']' {
			childPath := path + "[" + strconv.Itoa(idx) + "]"
			child, err := parseJSONNode(dec, childPath, strconv.Itoa(idx))
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, child)
			idx++
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return node, nil

	case '"':
		val, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		return &JSONNode{Path: path, Key: key, Kind: JSONString, RawValue: string(val)}, nil

	case '0':
		val, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		return &JSONNode{Path: path, Key: key, Kind: JSONNumber, RawValue: string(val)}, nil

	case 't', 'f':
		val, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		return &JSONNode{Path: path, Key: key, Kind: JSONBool, RawValue: string(val)}, nil

	case 'n':
		val, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		return &JSONNode{Path: path, Key: key, Kind: JSONNull, RawValue: string(val)}, nil

	default:
		return nil, fmt.Errorf("无法解析 JSON 节点: %q", kind)
	}
}

func formatJSONChildPath(parentPath, key string) string {
	if isSimpleJSONPathKey(key) {
		return parentPath + "." + key
	}
	return parentPath + "[" + strconv.Quote(key) + "]"
}

func isSimpleJSONPathKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' {
			continue
		}
		if i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}
