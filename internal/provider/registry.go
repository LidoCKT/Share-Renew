package provider

import "strings"

// Registry maps URLs to registered platform providers.
type Registry struct {
	providers []Provider
}

func NewRegistry(providers ...Provider) *Registry {
	return &Registry{providers: providers}
}

// Detect returns the first provider matching rawURL, or nil if unsupported.
func (r *Registry) Detect(rawURL string) Provider {
	trimmed := strings.TrimSpace(rawURL)
	for _, p := range r.providers {
		if p.MatchURL(trimmed) {
			return p
		}
	}
	return nil
}

// ByName returns a provider by its canonical name.
func (r *Registry) ByName(name string) Provider {
	for _, p := range r.providers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}
