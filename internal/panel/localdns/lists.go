package localdns

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"panel/internal/panel/routing"
)

// Keep the last complete copy across failed refreshes.
const maxListBytes = 40 << 20

type feed struct {
	list      atomic.Pointer[domainList]
	listError atomic.Bool
}

// Published lists are immutable. Reuse an existing snapshot when only
// unrelated DNS settings change. Each feed still owns its refresh timer.
func (r *feed) inherit(old *feed) {
	r.list.Store(old.list.Load())
	r.listError.Store(old.listError.Load())
}

func isTIF(name string) bool { return name == "tif" || name == "tif.medium" || name == "tif.mini" }

func (l *domainList) contains(name string) bool {
	if l == nil {
		return false
	}
	_, ok := slices.BinarySearch(l.domains, name)
	return ok
}

type domainList struct {
	domains []string
	updated int64
}

func isHaGeZi(filter string) bool { return filter == "light" || filter == "multi" || filter == "pro" }

var listName = regexp.MustCompile(`^[a-z0-9_-]{1,63}(\.[a-z0-9_-]{1,63})+$`)

// HaGeZi publishes ASCII domain labels. Check and lowercase in the
// scanner buffer before copying into the immutable list.
func normalizeLabel(line []byte) bool {
	if len(line) > 253 {
		return false
	}
	width := 0
	dotted := false
	for i, b := range line {
		switch {
		case b == '.':
			if width == 0 || width > 63 {
				return false
			}
			dotted = true
			width = 0
			continue
		case b >= 'A' && b <= 'Z':
			line[i] = b + ('a' - 'A')
		case b >= 'a' && b <= 'z', b >= '0' && b <= '9', b == '-', b == '_':
		default:
			return false
		}
		width++
	}
	return dotted && width > 0 && width <= 63
}

func parseList(src io.Reader) ([]string, error) {
	var entries []string
	var names strings.Builder
	scan := bufio.NewScanner(src)
	expected, rows := 0, 0
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		const header = "# Number of entries:"
		if expected == 0 && rows == 0 && bytes.HasPrefix(line, []byte(header)) {
			expected, _ = strconv.Atoi(string(bytes.TrimSpace(line[len(header):])))
			if expected < 1000 || expected > 2_000_000 {
				return nil, errors.New("invalid domain count")
			}
			entries = make([]string, 0, expected)
		}
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		rows++
		if rows%4096 == 0 && runtime.GOMAXPROCS(0) == 1 {
			runtime.Gosched()
		}
		if rows > expected {
			return nil, errors.New("domain count mismatch")
		}
		name := bytes.TrimPrefix(line, []byte("*."))
		if normalizeLabel(name) {
			// Share fixed-size chunks instead of allocating a million small strings.
			if names.Cap()-names.Len() < len(name) {
				names.Reset()
				names.Grow(64 << 10)
			}
			start := names.Len()
			names.Write(name)
			entries = append(entries, names.String()[start:])
		}
	}
	sortDomains(entries)
	entries = slices.Compact(entries)
	if scan.Err() != nil || expected < 1000 || rows != expected || len(entries) < rows*99/100 {
		return nil, errors.New("invalid or incomplete wildcard list")
	}
	return entries, nil
}

// Parsing and sorting large lists can occupy the only CPU on a small VPS.
// Yield to pending requests periodically without delaying idle startup.
func sortDomains(entries []string) {
	if slices.IsSorted(entries) {
		return
	}
	if runtime.GOMAXPROCS(0) > 1 {
		slices.Sort(entries)
		return
	}
	var comparisons uint16
	slices.SortFunc(entries, func(a, b string) int {
		comparisons++
		if comparisons == 0 {
			runtime.Gosched()
		}
		return strings.Compare(a, b)
	})
}

func (r *feed) startList(ctx context.Context, dir, name string) {
	file := "hagezi-" + name + ".txt"
	if routing.ValidListURL(name) {
		file = fmt.Sprintf("domains-%x.txt", sha256.Sum256([]byte(name)))
	} else if !isHaGeZi(name) && !isTIF(name) {
		return
	}
	path := filepath.Join(dir, file)
	wait := time.Duration(0)
	if current := r.list.Load(); current != nil {
		wait = min(24*time.Hour, time.Until(time.Unix(current.updated, 0).Add(24*time.Hour)))
	} else if dir != "" {
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Size() <= maxListBytes {
			if f, err := os.Open(path); err == nil {
				domains, err := parseFeed(name, f)
				f.Close()
				if err == nil {
					r.list.Store(&domainList{domains, fi.ModTime().Unix()})
					wait = min(24*time.Hour, time.Until(fi.ModTime().Add(24*time.Hour)))
				}
			}
		}
	}
	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			err := r.refresh(ctx, dir, path, name)
			if ctx.Err() != nil {
				return
			}
			r.listError.Store(err != nil)
			if err == nil {
				timer.Reset(24 * time.Hour)
			} else {
				timer.Reset(time.Hour)
			}
		}
	}()
}

var download = &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (r *feed) refresh(ctx context.Context, dir, path, name string) error {
	if (!isHaGeZi(name) && !isTIF(name) && !routing.ValidListURL(name)) || dir == "" {
		return errors.New("invalid DNS list location")
	}
	endpoint := "https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/wildcard/" + name + ".txt"
	client := download
	limit := int64(maxListBytes)
	if routing.ValidListURL(name) {
		client = publicClient
		endpoint = name
		limit = customLimit
	}
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("list HTTP %d", res.StatusCode)
	}
	if res.ContentLength > limit {
		return errors.New("invalid list size")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".dns-list-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// Stream to disk while parsing. Large feeds no longer need a second
	// complete copy in a growing byte buffer.
	dst := bufio.NewWriterSize(f, 64<<10)
	src := &io.LimitedReader{R: res.Body, N: limit + 1}
	domains, err := parseFeed(name, io.TeeReader(src, dst))
	if src.N == 0 {
		err = errors.New("invalid list size")
	}
	if err == nil {
		err = dst.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	r.list.Store(&domainList{domains, time.Now().Unix()})
	return nil
}
