//go:build !windows && !darwin && !linux

package workdocs

func ParseDocumentBytesWithAnydoc(_ []byte, _ string) (NativeDocParseResult, bool) {
	return NativeDocParseResult{}, false
}
