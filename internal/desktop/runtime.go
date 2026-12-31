package desktop

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Session is the public part of an in-instance desktop. Only the stable,
// daemon-generated ID is ever used to locate a directory or a socket.
type Session struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Environment string `json:"environment"`
}

// Exit statuses the daemon translates into the corresponding RPC errors.
const (
	ExitNotFound          = 3
	ExitDuplicate         = 4
	ExitClipboardFallback = 5
	// Match the default TigerVNC maximum clipboard payload.
	MaxClipboardBytes = 256 << 10
)

func ValidID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidateName checks an explicit desktop name. An empty name on create
// requests an automatic one, assigned under the registry lock.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("desktop name cannot be empty")
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("desktop name must be text without control characters")
	}
	if utf8.RuneCountInString(name) > 64 {
		return errors.New("desktop name cannot exceed 64 characters")
	}
	return nil
}

// The staged binary lives at fleetlaunch.RemotePath. This package is also
// linked into clients, which must not import fleetlaunch or backend.
func helperArgs(action string, args ...string) []string {
	return append([]string{"/usr/bin/fleet", "desktop-helper", action}, args...)
}

func CreateArgs(id, environment, name string) []string {
	return helperArgs("create", id, environment, name)
}

func ListArgs() []string { return helperArgs("list") }

func RenameArgs(id, name string) []string { return helperArgs("rename", id, name) }

func StopArgs(id string) []string { return helperArgs("stop", id) }

func AttachArgs(id string) []string { return helperArgs("attach", id) }

func PointerArgs(id string) []string { return helperArgs("pointer", id) }

// Coder SSH leaves stdin open. Give set an explicit byte count and keep the
// clipboard contents on stdin. An older helper rejects the extra argument
// instead of copying a length prefix into the user's clipboard.
func ClipboardArgs(id, direction string, size int) []string {
	args := helperArgs("clipboard", id, direction)
	if direction == "set" {
		args = append(args, strconv.Itoa(size))
	}
	return args
}
