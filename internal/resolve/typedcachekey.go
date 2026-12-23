package resolve

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	cacheKey        = "cache"
	keyKey          = "key"
	filesKey        = "files"
	filesCommitsKey = "files_commits"
	prefixKey       = "prefix"
)

const (
	textCacheKeySlash    = `config cannot contain the "/" character`
	textCacheKeyDots     = `config cannot be "." or ".."`
	textCacheKeyForm     = "should be a hash, a string or a symbol"
	textCacheKeyString   = "config should be a string or symbol"
	textCacheKeyOneOf    = "config must use exactly one of these keys: " + filesKey + ", " + filesCommitsKey
	textCacheFilesFew    = "config requires at least %d item"
	textCacheFilesMany   = "config has too many items (maximum is %d)"
	cacheFilesMinimum    = 1
	cacheFilesMaximum    = 2
	cacheKeyCurrentDir   = "."
	cacheKeyParentDir    = ".."
	cacheKeyPathSplitter = "/"
)

func (t *typer) cacheKeys(fields []yamlutil.Entry, loc string) {
	if cache, written := writes(fields, cacheKey); written {
		t.cache(cache, loc)
	}
}

func (t *typer) cache(cache yamlutil.Entry, loc string) {
	if t.asTemplate {
		return
	}

	cacheLoc := locate(loc, cacheKey)
	if items, isSequence := yamlutil.Sequence(cache.Value); isSequence {
		for _, item := range items {
			t.cacheItemKey(item, cacheLoc)
		}

		return
	}
	t.cacheItemKey(cache.Value, cacheLoc)
}

func (t *typer) cacheItemKey(n yamlutil.Node, loc string) {
	fields, isMapping := t.files.Mapping(t.file, n)
	if !isMapping {
		return
	}
	key, written := writes(fields, keyKey)
	if !written {
		return
	}

	here := locate(loc, keyKey)
	at := position(key.Pos)
	v, ok := yamlutil.Value(key.Value)
	switch {
	case !ok || v == nil:
	case isMappingNode(t.file, key.Value):
		t.complexCacheKey(key.Value, here, at)
	case isSequenceNode(key.Value):
	default:
		name, isString := v.(string)
		if !isString {
			t.diags.Add(errs.New(checkCachekey, at, serverText(here, textCacheKeyForm)))

			return
		}
		t.cacheKeyName(name, here, at)
	}
}

func (t *typer) complexCacheKey(n yamlutil.Node, loc string, at errs.Position) {
	fields, _ := t.files.Mapping(t.file, n)

	files, hasFiles := writes(fields, filesKey)
	commits, hasCommits := writes(fields, filesCommitsKey)
	if hasFiles == hasCommits {
		t.diags.Add(errs.New(checkCachekey, at, serverText(loc, textCacheKeyOneOf)))

		return
	}
	for _, field := range fields {
		if !slices.Contains(complexKeyFields(), field.Key) {
			return
		}
	}
	if hasFiles {
		t.cacheKeyFiles(files, loc)
	}
	if hasCommits {
		t.cacheKeyFiles(commits, loc)
	}

	prefix, hasPrefix := writes(fields, prefixKey)
	if !hasPrefix {
		return
	}
	here := locate(loc, prefixKey)
	prefixAt := position(prefix.Pos)
	v, ok := yamlutil.Value(prefix.Value)
	switch {
	case !ok || v == nil, isMappingNode(t.file, prefix.Value), isSequenceNode(prefix.Value):
	default:
		name, isString := v.(string)
		if !isString {
			t.diags.Add(errs.New(checkCachekey, prefixAt, serverText(here, textCacheKeyString)))

			return
		}
		t.cacheKeyName(name, here, prefixAt)
	}
}

func complexKeyFields() []string {
	return []string{filesKey, filesCommitsKey, prefixKey}
}

func (t *typer) cacheKeyFiles(field yamlutil.Entry, loc string) {
	items, isSequence := yamlutil.Sequence(field.Value)
	if !isSequence {
		return
	}

	here := locate(loc, field.Key)
	at := position(field.Pos)
	switch {
	case len(items) < cacheFilesMinimum:
		t.diags.Add(errs.New(checkCachekey, at, serverText(here, fmt.Sprintf(textCacheFilesFew, cacheFilesMinimum))))
	case len(items) > cacheFilesMaximum:
		t.diags.Add(errs.New(checkCachekey, at, serverText(here, fmt.Sprintf(textCacheFilesMany, cacheFilesMaximum))))
	}
}

// No length limit on cache:key: the 255 belongs to policy, ADR-0200
func (t *typer) cacheKeyName(name, loc string, at errs.Position) {
	switch path := cgiUnescape(name); {
	case strings.Contains(path, cacheKeyPathSplitter):
		t.diags.Add(errs.New(checkCachekey, at, serverText(loc, textCacheKeySlash)))
	case path == cacheKeyCurrentDir || path == cacheKeyParentDir:
		t.diags.Add(errs.New(checkCachekey, at, serverText(loc, textCacheKeyDots)))
	}
}

// Asked once where written; the server's repeat through the job is not reproduced: ADR-0206 D2
func (t *typer) handedToJob(job, key string) bool {
	if t.origins == nil {
		return false
	}
	path := yamlutil.Path{yamlutil.Key(job), yamlutil.Key(key)}
	o, found := t.origins.Lookup(path.String())

	return found && (o.Kind == model.OriginDefault || o.Kind == model.OriginGlobal)
}

func isMappingNode(file string, n yamlutil.Node) bool {
	_, isMapping := yamlutil.Mapping(file, n)

	return isMapping
}

func isSequenceNode(n yamlutil.Node) bool {
	_, isSequence := yamlutil.Sequence(n)

	return isSequence
}

func cgiUnescape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '+':
			b.WriteByte(' ')
		case c == '%' && i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]):
			b.WriteByte(hexValue(s[i+1])<<4 | hexValue(s[i+2]))
			i += 2
		default:
			b.WriteByte(c)
		}
	}

	return b.String()
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func hexValue(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}
