//go:build !windows && !darwin

package workdocs

import "errors"

func probeLocalORTRuntime(modelDir string) (dllPath string, version string, ok bool) {
	return "", "", false
}

func openPlatformORTBackend(modelDir, modelONNXPath string) (localNERBackend, string, error) {
	return nil, "", errors.New("当前平台暂不支持本地 ONNX Runtime 推理")
}

func platformORTLibFilename() string {
	return ""
}

func platformORTArchHints() []string {
	return nil
}

func platformNeedsORTDownload(modelDir string) bool {
	return false
}

func platformORTDownloadCandidates() []string {
	return nil
}
