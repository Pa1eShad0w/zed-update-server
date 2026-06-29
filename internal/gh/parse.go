// Package gh contains GitHub-facing helpers for the intranet update worker:
// the fork-tag whitelist, SHA256SUMS parsing, and a thin client wrapper.
package gh

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strings"
)

// forkTagRE matches release tags of the form vX.Y.Z-fork.N.
// Source of truth for the worker's "is this a fork release we should
// mirror?" decision; matches the regex used by the GitHub Actions
// workflow filter and by spec §3.5.
var forkTagRE = regexp.MustCompile(`^v\d+\.\d+\.\d+-fork\.\d+$`)

// sumsRE matches one line of `sha256sum -b` (binary mode) or
// `sha256sum` (text mode) output:
//
//	<64-hex>  <filename>      (text mode, two spaces)
//	<64-hex> *<filename>      (binary mode, asterisk-prefixed)
//
// The capture groups are (hash, filename).
var sumsRE = regexp.MustCompile(`^([0-9a-fA-F]{64})\s+\*?(\S+)\s*$`)

// IsForkTag returns true for tags matching v<major>.<minor>.<patch>-fork.<n>.
// Anything else (missing leading v, missing fork suffix, extra prerelease
// segments, build metadata, ...) is rejected so only canonical fork releases
// land in the distribution tree.
func IsForkTag(tag string) bool {
	return forkTagRE.MatchString(tag)
}

// ParseSHA256SUMS parses GNU sha256sum output. Accepts both text mode
// (two-space separator) and binary mode (`*` filename prefix). Returns
// filename -> lowercase hex hash.
//
// Malformed lines (wrong hex length, missing filename, etc.) are reported
// as an error rather than silently skipped — half-parsed sums files have
// historically caused checksum-by-omission bugs and we'd rather fail loud.
func ParseSHA256SUMS(data []byte) (map[string]string, error) {
	out := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		m := sumsRE.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("malformed SHA256SUMS line: %q", line)
		}
		out[m[2]] = strings.ToLower(m[1])
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
