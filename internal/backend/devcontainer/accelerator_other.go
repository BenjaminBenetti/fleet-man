//go:build !linux

package devcontainer

func renderNodes() []Accelerator { return nil }

func localNVIDIAModel() string { return "" }
