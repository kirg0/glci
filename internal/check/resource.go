package check

import (
	"errors"
	"net/url"
	"strings"
	"time"
)

type ResourceKey string

func (k ResourceKey) Class() string {
	class, _, ok := k.split()
	if !ok {
		return ""
	}

	return class
}

func (k ResourceKey) Network() bool {
	return k.class().network
}

func (k ResourceKey) Host() string {
	_, rest, _ := k.split()

	return k.class().host(rest)
}

func (k ResourceKey) split() (class, rest string, ok bool) {
	class, rest, found := strings.Cut(string(k), ":")
	if !found || class == "" || rest == "" {
		return "", "", false
	}

	return class, rest, true
}

func (k ResourceKey) class() resourceClass {
	if c, ok := knownClass(k); ok {
		return c
	}
	name, _, _ := k.split()

	return resourceClass{
		name:    name,
		network: true,
		host:    func(string) string { return "class:" + name },
		timeout: defaultProbeTimeout,
	}
}

const defaultProbeTimeout = 10 * time.Second

type resourceClass struct {
	name     string
	network  bool
	unstored bool
	host     func(rest string) string
	timeout  time.Duration
}

func resourceClasses() []resourceClass {
	return []resourceClass{
		{name: "url", network: true, host: urlHost, timeout: 10 * time.Second},
		{name: "gitlab", network: true, host: func(string) string { return "gitlab" }, timeout: 15 * time.Second},
		// The key names the host, while the answer depends on the image whose credentials were tried
		{name: "registry", network: true, unstored: true, host: strings.ToLower, timeout: defaultProbeTimeout},
		{name: "image", network: true, host: imageHost, timeout: 10 * time.Minute},
		{name: "runtime", network: false, host: noHost, timeout: maxRuntimeCandidates * runtimePingTimeout},
		{name: "git", network: false, host: noHost, timeout: defaultProbeTimeout},
		{name: "fs", network: false, host: noHost, timeout: defaultProbeTimeout},
		{name: "disk", network: false, host: noHost, timeout: defaultProbeTimeout},
		{name: "net", network: true, host: strings.ToLower, timeout: networkDialTimeout},
		{name: "ratelimit", network: true, host: strings.ToLower, timeout: defaultProbeTimeout},
	}
}

func noHost(string) string { return "" }

func urlHost(rest string) string {
	u, err := url.Parse(rest)
	if err != nil || u.Host == "" {
		return strings.ToLower(rest)
	}

	return strings.ToLower(u.Host)
}

func ImageKey(name, platform string) ResourceKey {
	if platform == "" {
		return ResourceKey("image:" + name)
	}

	return ResourceKey("image:" + name + "@" + platform)
}

func LocalImageKey(name, platform string) ResourceKey {
	return ResourceKey("runtime:" + string(ImageKey(name, platform)))
}

func registryKey(host string) ResourceKey {
	return ResourceKey("registry:" + host)
}

func rateLimitKey(host string) ResourceKey {
	return ResourceKey("ratelimit:" + host)
}

func imageHost(rest string) string {
	name, _, _ := strings.Cut(rest, "@")
	first, _, nested := strings.Cut(name, "/")
	if nested && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return strings.ToLower(first)
	}

	return "docker.io"
}

var ErrOffline = errors.New("network resource is not touched under --offline")

var ErrMalformedKey = errors.New("malformed resource key")

type Probe struct {
	Status    Status
	Detail    string
	ETag      string
	CheckedAt time.Time
	TTL       time.Duration
}

const offlineDetail = "network resource not touched under --offline"

func SkippedOffline() Result {
	return Result{
		Status: StatusSkip,
		Reason: SkipReasonOffline,
		Detail: offlineDetail,
	}
}
