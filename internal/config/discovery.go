package config

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/catwalk/v3/pkg/embedded"
	"github.com/charmbracelet/crush/internal/discover"
)

// discoveryProbeTimeout bounds the inline probe of a provider that has no
// cached models yet.
const discoveryProbeTimeout = 3 * time.Second

// discoveryJob is one custom provider whose models come from its /models
// endpoint.
type discoveryJob struct {
	id           string
	cfg          discover.Config
	providerType string
}

// discoveredModels is the on-disk cache entry for one provider. BaseURL is
// the unresolved config value, so pointing a provider elsewhere invalidates
// its entry.
type discoveredModels struct {
	BaseURL string          `json:"base_url"`
	Models  []catwalk.Model `json:"models"`
}

// discoveryJobs returns the custom providers that need model discovery:
// enabled, with a base URL, and either opted in through discover_models or
// lacking an explicit models list.
func discoveryJobs(c *Config, known map[string]bool) []discoveryJob {
	var jobs []discoveryJob
	for id, pc := range c.Providers.Seq2() {
		if known[id] || pc.Disable || pc.BaseURL == "" || pc.Catalog != nil {
			continue
		}
		if !discoveryWanted(pc, pc.Models) {
			continue
		}
		jobs = append(jobs, discoveryJob{
			id:           id,
			cfg:          discoveryConfig(id, pc),
			providerType: string(cmp.Or(pc.Type, catwalk.TypeCompletions)),
		})
	}
	return jobs
}

// discoveryWanted reports whether a custom provider consents to model
// discovery. userModels is the provider's user-configured model list: at
// load time that is pc.Models itself; on reload it is the list the store
// recorded before load-time discovery merged endpoint models into
// pc.Models. A provider with a curated, non-empty models list is never
// discovered unless it sets discover_models: true, and an empty list
// implies consent unless discover_models: false opts out.
func discoveryWanted(pc ProviderConfig, userModels []catwalk.Model) bool {
	if pc.AutoDiscoverModels != nil {
		return *pc.AutoDiscoverModels
	}
	return len(userModels) == 0
}

// discoveryConfig is the discovery request for one custom provider.
func discoveryConfig(id string, pc ProviderConfig) discover.Config {
	return discover.Config{
		ID:           cmp.Or(pc.ID, id),
		BaseURL:      pc.BaseURL,
		APIKey:       pc.APIKey,
		ExtraHeaders: pc.ExtraHeaders,
		APIType:      string(cmp.Or(pc.Type, catwalk.TypeCompletions)),
	}
}

// resolveDiscoveredModels returns each job's models: cached ones as is, for
// RefreshCatalogs to update later, and the rest probed inline. A failed probe
// is cached as empty so an unreachable host only delays the first startup.
func (s *ConfigStore) resolveDiscoveredModels(ctx context.Context, jobs []discoveryJob, resolver VariableResolver) map[string][]catwalk.Model {
	found := make(map[string][]catwalk.Model, len(jobs))
	var cached, misses []discoveryJob
	for _, job := range jobs {
		if models, ok := s.cachedModels(job); ok {
			found[job.id] = models
			cached = append(cached, job)
			continue
		}
		misses = append(misses, job)
	}
	s.cachedDiscovery = cached

	probeCtx, cancel := context.WithTimeout(ctx, discoveryProbeTimeout)
	defer cancel()
	probed := s.probeAndCache(probeCtx, misses, resolver)
	for _, job := range misses {
		models, ok := probed[job.id]
		if !ok {
			s.cacheModels(job, nil)
			continue
		}
		found[job.id] = models
	}
	return found
}

// probeAndCache discovers models for jobs concurrently and caches every
// non-empty result. Failures are logged and left out of the returned map.
func (s *ConfigStore) probeAndCache(ctx context.Context, jobs []discoveryJob, resolver VariableResolver) map[string][]catwalk.Model {
	found := make(map[string][]catwalk.Model, len(jobs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() {
			models, err := discover.DiscoverModels(ctx, job.cfg, resolver)
			if err != nil {
				slog.Warn("Model discovery failed", "provider", job.id, "error", err)
				return
			}
			if len(models) == 0 {
				return
			}
			models = enrichModels(ctx, job, resolver, models)
			slog.Info("Discovered models for provider", "provider", job.id, "count", len(models))
			s.cacheModels(job, models)
			mu.Lock()
			found[job.id] = models
			mu.Unlock()
		})
	}
	wg.Wait()
	return found
}

// discoveryCachePath is empty when the store has no data directory, which
// disables the cache.
func (s *ConfigStore) discoveryCachePath(providerID string) string {
	if s.globalDataPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.globalDataPath), "discovered_models", url.PathEscape(providerID)+".json")
}

func (s *ConfigStore) cachedModels(job discoveryJob) ([]catwalk.Model, bool) {
	path := s.discoveryCachePath(job.id)
	if path == "" {
		return nil, false
	}
	entry, _, err := newCache[discoveredModels](path).Get()
	if err != nil || entry.BaseURL != job.cfg.BaseURL {
		return nil, false
	}
	return entry.Models, true
}

func (s *ConfigStore) cacheModels(job discoveryJob, models []catwalk.Model) {
	path := s.discoveryCachePath(job.id)
	if path == "" {
		return
	}
	entry := discoveredModels{BaseURL: job.cfg.BaseURL, Models: models}
	if err := newCache[discoveredModels](path).Store(entry); err != nil {
		slog.Warn("Failed to cache discovered models", "provider", job.id, "error", err)
	}
}

// mergeModels appends the discovered models whose IDs the config does not
// already list; models from the config win.
func mergeModels(configured, discovered []catwalk.Model) []catwalk.Model {
	listed := make(map[string]bool, len(configured))
	for _, m := range configured {
		listed[m.ID] = true
	}
	merged := slices.Clone(configured)
	for _, m := range discovered {
		if !listed[m.ID] {
			merged = append(merged, m)
		}
	}
	return merged
}

// modelDiscoveryTimeout bounds each provider's probe on an interactive
// model-discovery reload. It is per provider, so one slow endpoint
// cannot consume another's budget, and sized for a remote gateway on a
// poor link rather than a healthy LAN.
const modelDiscoveryTimeout = 15 * time.Second

// ReloadModelDiscovery re-runs model discovery for every custom provider
// eligible for it and merges the results into the in-memory config. It
// returns the number of models added across all providers.
//
// Eligibility matches load exactly (see discoveryWanted): a reload never
// widens consent, it only re-probes providers load would have probed,
// including providers load dropped because discovery failed and they
// had no user-specified models (e.g. Crush started before Ollama), which
// are resurrected here when their endpoint comes back.
//
// The network I/O runs without holding writeMu so config mutators (e.g.
// model selection) are never blocked behind slow provider endpoints. The
// merge goes through mutateInMemory and re-reads each provider fresh, so
// concurrent changes to other provider fields (e.g. an OAuth token
// refresh) are preserved.
//
// It returns an error when every eligible provider failed discovery so
// total failure is distinguishable from "no new models".
func (s *ConfigStore) ReloadModelDiscovery(ctx context.Context) (int, error) {
	cfg := s.Config()

	// Snapshot the discovery bookkeeping under a brief lock.
	s.writeMu.Lock()
	userModels := maps.Clone(s.userConfiguredModels)
	failed := maps.Clone(s.failedDiscoveryProviders)
	s.writeMu.Unlock()

	known := make(map[string]bool, len(s.knownProviders))
	if cfg.Options == nil || !cfg.Options.DisableDefaultProviders {
		for _, p := range s.knownProviders {
			known[string(p.ID)] = true
		}
	}

	// Build the candidate set from the live providers plus the ones load
	// dropped after failed discovery. Models is seeded with the recorded
	// user-configured list (not the current, possibly discovery-merged
	// one) so re-discovery prunes endpoint-removed models while keeping
	// user-specified ones.
	candidates := make(map[string]ProviderConfig)
	for id, pc := range cfg.Providers.Seq2() {
		if um, ok := userModels[id]; ok {
			pc.Models = um
		}
		candidates[id] = pc
	}
	for id, pc := range failed {
		if _, ok := candidates[id]; !ok {
			candidates[id] = pc
		}
	}

	var jobs []discoveryJob
	for id, pc := range candidates {
		if known[id] || pc.Disable || pc.BaseURL == "" || pc.Catalog != nil {
			continue
		}
		if !discoveryWanted(pc, pc.Models) {
			continue
		}
		cfg := discoveryConfig(id, pc)
		// The user's own models ride along, so they always survive and
		// take precedence over endpoint models.
		cfg.ExistingModels = pc.Models
		jobs = append(jobs, discoveryJob{
			id:           id,
			cfg:          cfg,
			providerType: string(cmp.Or(pc.Type, catwalk.TypeCompletions)),
		})
	}
	results, failures := s.rediscover(ctx, jobs, s.Resolver(), modelDiscoveryTimeout)
	if len(jobs) > 0 && failures == len(jobs) {
		return 0, fmt.Errorf("model discovery failed for all %d eligible providers", failures)
	}

	added := 0
	s.mutateInMemory(func(c *Config) {
		for id, models := range results {
			if len(models) == 0 {
				continue
			}
			// Re-read the provider fresh under writeMu and write only
			// the merged Models onto it, so concurrent changes to other
			// fields (OAuth tokens, header edits, ...) are not clobbered.
			pc, ok := c.Providers.Get(id)
			if !ok {
				// Resurrect a provider dropped at load. writeMu is
				// held by mutateInMemory, so touching the failed map
				// here is safe.
				fp, wasFailed := s.failedDiscoveryProviders[id]
				if !wasFailed {
					continue
				}
				fp.Models = models
				c.Providers.Set(id, fp)
				delete(s.failedDiscoveryProviders, id)
				added += len(models)
				slog.Info("Recovered provider via model discovery",
					"provider", id, "count", len(models))
				continue
			}
			newCount := 0
			have := make(map[string]bool, len(pc.Models))
			for _, m := range pc.Models {
				have[m.ID] = true
			}
			for _, m := range models {
				if !have[m.ID] {
					newCount++
				}
			}
			pc.Models = models
			c.Providers.Set(id, pc)
			if newCount > 0 {
				added += newCount
				slog.Info("Reloaded models for provider",
					"provider", id, "added", newCount, "count", len(models))
			}
		}
	})
	return added, nil
}

// rediscover probes every job concurrently, each under its own
// perProviderTimeout so one slow endpoint cannot consume another's
// budget, and caches every non-empty result. It returns the found models
// by provider and the number of providers whose probe failed or reported
// nothing.
func (s *ConfigStore) rediscover(ctx context.Context, jobs []discoveryJob, resolver VariableResolver, perProviderTimeout time.Duration) (map[string][]catwalk.Model, int) {
	found := make(map[string][]catwalk.Model, len(jobs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, perProviderTimeout)
			defer cancel()

			models, err := discover.DiscoverModels(probeCtx, job.cfg, resolver)
			if err != nil {
				slog.Warn("Model discovery failed", "provider", job.id, "error", err)
				mu.Lock()
				found[job.id] = nil
				mu.Unlock()
				return
			}
			if len(models) > 0 {
				models = enrichModels(probeCtx, job, resolver, models)
				s.cacheModels(job, models)
			}
			mu.Lock()
			found[job.id] = models
			mu.Unlock()
		})
	}
	wg.Wait()

	failures := 0
	for _, models := range found {
		if len(models) == 0 {
			failures++
		}
	}
	return found, failures
}

// enrichModels describes the discovered models: the provider's enricher
// fills what its richer endpoints know, then the embedded catwalk catalog
// fills whatever both leave unset for a custom provider named after a
// catalog provider (a "zai" or "hyper" entry under
// disable_default_providers), whose bare /models IDs would otherwise run
// with no context window and no reasoning settings.
func enrichModels(ctx context.Context, job discoveryJob, resolver VariableResolver, models []catwalk.Model) []catwalk.Model {
	if enricher := discover.GetEnricher(job.cfg.ID, job.providerType); enricher != nil {
		models, _ = enricher.EnrichModels(ctx, job.cfg, resolver, models)
	}
	return discover.MergeCatalog(models, catalogModels(job.cfg.ID, catwalk.Type(job.providerType)))
}

// embeddedCatalog indexes the catwalk catalog bundled with Crush by
// provider ID. It is parsed once, on first use.
var embeddedCatalog = sync.OnceValue(func() map[string]catwalk.Provider {
	all := embedded.GetAll()
	index := make(map[string]catwalk.Provider, len(all))
	for _, p := range all {
		index[string(p.ID)] = p
	}
	return index
})

// catalogModels returns the catalog models describing a custom provider's
// discovered models, or nil when Crush has no catalog for it. A custom
// provider is matched to a catalog entry by ID, and only when both speak
// the same API type: metadata for one wire protocol (Gemini's native
// API, say) does not describe another (its OpenAI-compatible endpoint).
func catalogModels(providerID string, providerType catwalk.Type) []catwalk.Model {
	p, ok := embeddedCatalog()[providerID]
	if !ok || p.Type != providerType {
		return nil
	}
	return p.Models
}
