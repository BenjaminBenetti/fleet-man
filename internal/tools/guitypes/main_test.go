package main

import (
	"bytes"
	"os"
	"testing"
)

func TestGeneratedTypesAreCurrent(t *testing.T) {
	want, err := os.ReadFile("../../../gui/src/api/proto.gen.ts")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	write(&got)
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatal("gui/src/api/proto.gen.ts is stale: run `make gui-types`")
	}
}
