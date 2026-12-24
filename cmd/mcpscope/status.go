package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/version"
)

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	m, err := migrate.LoadForStatus(*mPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	brokerReachable := false
	brokerTransport := ""
	brokerByID := map[string]broker.ServerStatus{}
	var cacheStats *cache.Stats
	if bc, err := broker.NewClient(m.Broker); err == nil {
		brokerTransport = bc.Transport
		if bc.Health(ctx) == nil {
			brokerReachable = true
			if list, err := bc.ListServers(ctx); err == nil {
				for _, s := range list {
					brokerByID[s.Name] = s
				}
			}
			if cs, err := bc.CacheStats(ctx); err == nil {
				cacheStats = cs
			}
		}
	}

	offlineKills := map[string]bool{}
	if !brokerReachable {
		if rawKills, kerr := os.ReadFile(filepath.Join(manifest.DefaultStateDir(), "state", "kills.json")); kerr == nil {
			_ = json.Unmarshal(rawKills, &offlineKills)
		}
	}

	type catalogRow struct {
		StdioMode         string   `json:"stdio_mode,omitempty"`
		AllowDaemonStdio  *bool    `json:"allow_daemon_stdio,omitempty"`
		Command           string   `json:"command,omitempty"`
		Args              []string `json:"args,omitempty"`
		Name              string   `json:"name"`
		Transport         string   `json:"transport"`
		URL               string   `json:"url,omitempty"`
		AuthTier          string   `json:"auth_tier"`
		Account           string   `json:"account,omitempty"`
		BrokerID          string   `json:"broker_id,omitempty"`
		BrokerAlive       bool     `json:"broker_alive"`
		Killed            bool     `json:"killed"`
		OAuthStatus       string   `json:"oauth_status,omitempty"`
		ToolCount         int      `json:"tool_count"`
		ReadOnlyToolCount int      `json:"readonly_tool_count"`
	}
	type repoServerRow struct {
		StdioMode        string   `json:"stdio_mode,omitempty"`
		AllowDaemonStdio *bool    `json:"allow_daemon_stdio,omitempty"`
		Command          string   `json:"command,omitempty"`
		Args             []string `json:"args,omitempty"`
		Exposure         string   `json:"exposure"`
		Name             string   `json:"name"`
		Transport        string   `json:"transport"`
		AuthTier         string   `json:"auth_tier"`
		Account          string   `json:"account,omitempty"`
		Enabled          bool     `json:"enabled"`
		BrokerID         string   `json:"broker_id,omitempty"`
		BrokerAlive      bool     `json:"broker_alive"`
		Killed           bool     `json:"killed"`
		OAuthStatus      string   `json:"oauth_status,omitempty"`
	}
	type repoRow struct {
		GatewayEnabled bool            `json:"gateway_enabled"`
		Slug           string          `json:"slug"`
		Path           string          `json:"path"`
		TrackOnly      bool            `json:"track_only"`
		Vendors        []string        `json:"vendors"`
		Servers        []repoServerRow `json:"servers"`
	}

	catNames := make([]string, 0, len(m.Servers))
	for sn := range m.Servers {
		catNames = append(catNames, sn)
	}
	sort.Strings(catNames)
	catalog := make([]catalogRow, 0, len(catNames))
	for _, sn := range catNames {
		sc := m.Servers[sn]
		bid := sc.EffectiveBrokerID(sn)
		row := catalogRow{
			Name:      sn,
			Transport: sc.Transport,
			URL:       sc.URL,
			AuthTier:  sc.EffectiveAuthTier(),
			Account:   sc.Account,
		}
		if sc.Transport == "stdio" {
			row.StdioMode = sc.EffectiveStdioMode()
			row.AllowDaemonStdio = &sc.AllowDaemonStdio
			row.Command, _ = manifest.RedactText(sc.Command)
			if len(sc.Args) > 0 {
				row.Args = make([]string, len(sc.Args))
				for i, a := range sc.Args {
					row.Args[i], _ = manifest.RedactText(a)
				}
			}
			if bs, ok := brokerByID[bid]; ok {
				row.BrokerAlive = bs.Connected
				row.Killed = !bs.Enabled
				row.ToolCount = bs.ToolCount
				row.ReadOnlyToolCount = bs.ReadOnlyToolCount
			} else if offlineKills[bid] {
				row.Killed = true
			}
		} else if sc.UsesDaemonProxy() {
			row.BrokerID = bid
			if bs, ok := brokerByID[bid]; ok {
				row.BrokerAlive = bs.Connected
				row.Killed = !bs.Enabled
				row.OAuthStatus = bs.EffectiveOAuthStatus()
				row.ToolCount = bs.ToolCount
				row.ReadOnlyToolCount = bs.ReadOnlyToolCount
			} else if brokerReachable {
				row.OAuthStatus = "unregistered"
			} else {
				row.OAuthStatus = "daemon_offline"
				row.Killed = offlineKills[bid]
			}
		}
		catalog = append(catalog, row)
	}

	slugs := make([]string, 0, len(m.Repos))
	for k := range m.Repos {
		slugs = append(slugs, k)
	}
	sort.Strings(slugs)

	repos := make([]repoRow, 0, len(slugs))
	for _, slug := range slugs {
		r := m.Repos[slug]
		srvNames := make([]string, 0, len(r.Servers))
		for sn := range r.Servers {
			srvNames = append(srvNames, sn)
		}
		sort.Strings(srvNames)
		rows := make([]repoServerRow, 0, len(srvNames))
		for _, sn := range srvNames {
			sc := m.Servers[sn]
			bid := sc.EffectiveBrokerID(sn)
			row := repoServerRow{
				Exposure:  r.Servers[sn].EffectiveExposure(),
				Name:      sn,
				Transport: sc.Transport,
				AuthTier:  sc.EffectiveAuthTier(),
				Account:   sc.Account,
				Enabled:   r.Servers[sn].Enabled,
			}
			if sc.Transport == "stdio" {
				row.StdioMode = sc.EffectiveStdioMode()
				row.AllowDaemonStdio = &sc.AllowDaemonStdio
				row.Command, _ = manifest.RedactText(sc.Command)
				if len(sc.Args) > 0 {
					row.Args = make([]string, len(sc.Args))
					for i, a := range sc.Args {
						row.Args[i], _ = manifest.RedactText(a)
					}
				}
				if bs, ok := brokerByID[bid]; ok {
					row.BrokerAlive = bs.Connected
					row.Killed = !bs.Enabled
				} else if offlineKills[bid] {
					row.Killed = true
				}
			} else if sc.UsesDaemonProxy() {
				row.BrokerID = bid
				if bs, ok := brokerByID[bid]; ok {
					row.BrokerAlive = bs.Connected
					row.Killed = !bs.Enabled
					row.OAuthStatus = bs.EffectiveOAuthStatus()
				} else if brokerReachable {
					row.OAuthStatus = "unregistered"
				} else {
					row.OAuthStatus = "daemon_offline"
					row.Killed = offlineKills[bid]
				}
			}
			rows = append(rows, row)
		}
		vendors := r.Vendors
		if vendors == nil {
			vendors = []string{}
		}
		repos = append(repos, repoRow{
			GatewayEnabled: r.GatewayEnabled(),
			Slug:           slug,
			Path:           r.Path,
			TrackOnly:      len(vendors) == 0,
			Vendors:        vendors,
			Servers:        rows,
		})
	}

	payload := map[string]any{
		"version":          version.Version,
		"manifest_path":    *mPath,
		"home_dir":         manifest.DefaultHomeDir(),
		"has_legacy_home":  migrate.HasLegacyHome(*mPath, m),
		"broker_reachable": brokerReachable,
		"broker_transport": brokerTransport,
		"broker_url":       m.Broker.BaseURL,
		"cache":            cacheStats,
		"catalog":          catalog,
		"repos":            repos,
	}
	if *asJSON {
		return printJSON(payload)
	}
	fmt.Printf("mcpscope %s | daemon=%v (%s) | %d server(s) | %d repo(s)\n", version.Version, brokerReachable, brokerTransport, len(catalog), len(repos))
	if cacheStats != nil {
		fmt.Printf("cache: entries=%d/%d hits=%d misses=%d coalesced=%d shadow=%d saved=%dB tier2=%v\n",
			cacheStats.Entries, cacheStats.MaxEntries, cacheStats.Hits, cacheStats.Misses, cacheStats.Coalesced, cacheStats.ShadowHits, cacheStats.BytesSaved, cacheStats.Tier2Enabled)
	}
	for _, r := range repos {
		fmt.Printf("\n%s (%s) [%s]\n", r.Slug, r.Path, strings.Join(r.Vendors, ","))
		for _, s := range r.Servers {
			state := "OFF"
			if s.Enabled {
				state = "ON"
			}
			if s.Killed {
				state += "/KILLED"
			}
			fmt.Printf("  - %-20s %-9s tier=%-14s oauth=%s\n", s.Name, state, s.AuthTier, s.OAuthStatus)
		}
	}
	return nil
}
