package main

import (
	"reflect"
	"testing"
)

func TestParseImageArgs(t *testing.T) {
	got := parseImageArgs([]string{"--flag", "", "  photoA.png  ", "-v", "photoB.webp"})
	want := []string{"photoA.png", "photoB.webp"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseImageArgs = %v, want %v", got, want)
	}
}
