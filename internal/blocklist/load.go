package blocklist

import (
	"fmt"
	"io"
	"os"
)

// MaxFileBytes caps a blocklist file. Even MaxEntries of the longest
// plausible lines fit far inside it; the cap exists so pointing
// -blocklist at the wrong file (a manifest, a binary) fails with a
// clear message instead of a parse error deep in garbage.
const MaxFileBytes = 8 << 20 // 8 MiB

// LoadFile reads and parses the blocklist at path. Errors name the
// path, so a startup failure says which file to fix.
func LoadFile(path string) (*List, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("blocklist %s: %w", path, err)
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > MaxFileBytes {
		return nil, fmt.Errorf("blocklist %s: file is larger than %d bytes", path, MaxFileBytes)
	}
	// The limit reader is the belt to Stat's braces: a file that
	// grows between the two still cannot be read without bound.
	l, err := Parse(io.LimitReader(f, MaxFileBytes))
	if err != nil {
		return nil, fmt.Errorf("blocklist %s: %w", path, err)
	}
	return l, nil
}
