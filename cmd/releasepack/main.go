package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"fancun/internal/releasepack"
)

func main() {
	product := flag.String("product", "Fancun", "ASCII product identifier (controls install dir and exe name)")
	displayName := flag.String("display-name", "", "human-readable display name for UI and shortcuts (defaults to -product)")
	version := flag.String("version", "dev", "release version")
	exePath := flag.String("exe", "bin/fancun.exe", "path to main executable")
	iconPath := flag.String("icon", "assets/logo.ico", "path to .ico icon")
	outputDir := flag.String("output", "dist/release", "output directory")
	keepZip := flag.Bool("keep-zip", false, "keep the portable zip alongside setup EXE")
	skipSetup := flag.Bool("skip-setup", false, "skip compiling setup EXE")
	standalone := flag.Bool("standalone", false, "package standalone app without Fancun suite sidecars")
	flag.Parse()

	result, err := releasepack.Build(releasepack.Options{
		ProductName: *product,
		DisplayName: *displayName,
		Version:     *version,
		ExePath:     *exePath,
		IconPath:    *iconPath,
		OutputDir:   *outputDir,
		KeepZip:     *keepZip,
		SkipSetup:   *skipSetup,
		Standalone:  *standalone,
	})
	if err != nil {
		log.Fatal(err)
	}

	raw, err := json.MarshalIndent(result.Manifest, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintln(os.Stdout, string(raw))
}
