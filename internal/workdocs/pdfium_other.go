//go:build !windows && !darwin && !linux

package workdocs

import (
	"context"
	"errors"
)

func InspectPDFBytesWithPDFium(_ []byte) (PDFInspectionResult, bool) {
	return PDFInspectionResult{}, false
}

func RenderPDFPagesToPNG(_ []byte, _ []int, _ int) (map[int][]byte, error) {
	return nil, errors.New("当前平台不支持 PDFium 渲染")
}

func RenderAndLocatePDFRedactions(_ []byte, _ int, _ func(text string) []RedactionSpan) ([]PDFRenderedPageForRedaction, bool, error) {
	return nil, false, errors.New("当前平台不支持 PDFium 视觉脱敏")
}

func RenderAndLocatePDFRedactionsEach(_ context.Context, _ []byte, _ int, _ func(text string) []RedactionSpan, _ func(totalPages int, page PDFRenderedPageForRedaction) error) (bool, error) {
	return false, errors.New("当前平台不支持 PDFium 视觉脱敏")
}
