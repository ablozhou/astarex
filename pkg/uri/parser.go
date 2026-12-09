package uri

import (
	"errors"
	"fmt"
	"net"
	"path"
	"strconv"
	"strings"
)

var (
	ErrInvalidScheme = errors.New("uri: scheme must be ax://")
	ErrEmptyDomain   = errors.New("uri: domain cannot be empty")
	ErrEmptyUser     = errors.New("uri: current user is not configured for ~")
	ErrInvalidPort   = errors.New("uri: invalid port")
	ErrInvalidPath   = errors.New("uri: invalid path")
)

// Config provides local defaults for ~ and /// shorthand expansion.
type Config struct {
	DefaultDomain string
	CurrentUser   string
}

// DefaultConfig returns sensible local defaults.
func DefaultConfig() Config {
	return Config{
		DefaultDomain: "local",
		CurrentUser:   "default",
	}
}

// Address represents a parsed, normalized ax:// URI.
type Address struct {
	User     string // Empty for domain-level public/shared space
	Domain   string // Lowercase domain name
	Port     int    // Optional port (0 if omitted)
	Path     string // Normalized POSIX path starting with "/"
	IsPublic bool   // True when no user is specified (e.g. ax://domain/path or ax:///path)
	Raw      string // Original input string
}

// Parse parses an ax:// URI using the provided default configuration.
func Parse(raw string, cfg Config) (*Address, error) {
	if !strings.HasPrefix(raw, "ax://") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidScheme, raw)
	}
	if cfg.DefaultDomain == "" {
		cfg.DefaultDomain = "local"
	}

	rest := strings.TrimPrefix(raw, "ax://")

	// Split authority and path at the first '/'.
	var authority, rawPath string
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		authority = rest[:idx]
		rawPath = rest[idx:]
	} else {
		authority = rest
		rawPath = "/"
	}

	addr := &Address{
		Raw: raw,
	}

	switch {
	case authority == "":
		// Triple slash: ax:///shared/...
		addr.Domain = strings.ToLower(cfg.DefaultDomain)
		if addr.Domain == "local" && cfg.CurrentUser != "" {
			// In local single-user mode, ax:/// is equivalent to ax://~/
			addr.User = cfg.CurrentUser
			addr.IsPublic = false
		} else {
			addr.IsPublic = true
		}
	case strings.HasPrefix(authority, "~"):
		// Tilde shorthand: ax://~/... or ax://~andy/...
		user := strings.TrimPrefix(authority, "~")
		if user == "" {
			if cfg.CurrentUser == "" {
				return nil, ErrEmptyUser
			}
			user = cfg.CurrentUser
		}
		addr.User = user
		addr.Domain = strings.ToLower(cfg.DefaultDomain)
	default:
		// Standard authority: [userinfo "@"] host [":" port]
		hostPort := authority
		if atIdx := strings.LastIndexByte(authority, '@'); atIdx >= 0 {
			addr.User = authority[:atIdx]
			hostPort = authority[atIdx+1:]
			if addr.User == "" {
				addr.IsPublic = true
			}
		} else {
			addr.IsPublic = true
		}

		host, port, err := splitHostPortOptional(hostPort)
		if err != nil {
			return nil, err
		}
		if host == "" {
			return nil, ErrEmptyDomain
		}
		addr.Domain = strings.ToLower(host)
		addr.Port = port
	}

	normPath, err := normalizePath(rawPath)
	if err != nil {
		return nil, err
	}
	addr.Path = normPath

	return addr, nil
}

func splitHostPortOptional(hostPort string) (string, int, error) {
	if hostPort == "" {
		return "", 0, ErrEmptyDomain
	}
	// Handle IPv6 [::1]:9000 or host:port
	if strings.HasPrefix(hostPort, "[") {
		if strings.Contains(hostPort, "]:") {
			h, pStr, err := net.SplitHostPort(hostPort)
			if err != nil {
				return "", 0, fmt.Errorf("%w: %v", ErrInvalidPort, err)
			}
			p, err := strconv.Atoi(pStr)
			if err != nil || p <= 0 || p > 65535 {
				return "", 0, fmt.Errorf("%w: %q", ErrInvalidPort, pStr)
			}
			return h, p, nil
		}
		return strings.Trim(hostPort, "[]"), 0, nil
	}

	if colonIdx := strings.LastIndexByte(hostPort, ':'); colonIdx >= 0 {
		h := hostPort[:colonIdx]
		pStr := hostPort[colonIdx+1:]
		p, err := strconv.Atoi(pStr)
		if err != nil || p <= 0 || p > 65535 {
			return "", 0, fmt.Errorf("%w: %q", ErrInvalidPort, pStr)
		}
		return h, p, nil
	}

	return hostPort, 0, nil
}

func normalizePath(p string) (string, error) {
	if p == "" {
		return "/", nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	// Check for null bytes
	if strings.IndexByte(p, 0) >= 0 {
		return "", ErrInvalidPath
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned, nil
}

// CanonicalAccount returns the canonical account identifier within the domain.
// For public/shared domain space without a user, returns "_public".
func (a *Address) CanonicalAccount() string {
	if a.User == "" {
		return "_public"
	}
	return strings.ToLower(a.User)
}

// Authority returns the canonical authority string (e.g. "andy@abloz.com" or "abloz.com:9000").
func (a *Address) Authority() string {
	var b strings.Builder
	if a.User != "" {
		b.WriteString(a.User)
		b.WriteByte('@')
	}
	b.WriteString(a.Domain)
	if a.Port > 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(a.Port))
	}
	return b.String()
}

// String returns the canonical ax:// URI.
func (a *Address) String() string {
	return "ax://" + a.Authority() + a.Path
}

// DomainBaseURL returns the HTTPS/HTTP base URL for domain discovery.
// Uses http:// for localhost/127.0.0.1 when a custom port is specified, otherwise https://.
func (a *Address) DomainBaseURL() string {
	scheme := "https"
	if a.Domain == "localhost" || a.Domain == "127.0.0.1" {
		scheme = "http"
	}
	if a.Port > 0 {
		return fmt.Sprintf("%s://%s:%d", scheme, a.Domain, a.Port)
	}
	return fmt.Sprintf("%s://%s", scheme, a.Domain)
}

// Join returns a new Address with a subpath joined to the current path.
func (a *Address) Join(sub string) *Address {
	cp := *a
	cp.Path = path.Clean(path.Join(a.Path, sub))
	if !strings.HasPrefix(cp.Path, "/") {
		cp.Path = "/" + cp.Path
	}
	cp.Raw = cp.String()
	return &cp
}

// HasPrefix reports whether a.Path is equal to or under the given prefix.
func HasPathPrefix(targetPath, prefix string) bool {
	target := path.Clean("/" + strings.TrimPrefix(targetPath, "/"))
	pref := path.Clean("/" + strings.TrimPrefix(prefix, "/"))
	if pref == "/" {
		return true
	}
	return target == pref || strings.HasPrefix(target, pref+"/")
}
