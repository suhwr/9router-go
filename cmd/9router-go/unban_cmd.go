package main

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/urfave/cli/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
)

func unbanCommand() *cli.Command {
	return &cli.Command{
		Name:      "unban",
		Usage:     "List or clear banned IPs (manual DB blocklist and live in-memory auto-bans)",
		ArgsUsage: "[ip | cidr | loopback]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "all", Usage: "clear every active manual and automatic IP ban"},
			&cli.StringFlag{Name: "addr", Usage: "running gateway base URL (defaults to http://127.0.0.1:<port>)"},
		},
		Action: func(c *cli.Context) error {
			return runUnban(c.App.Writer, c.String("addr"), c.Bool("all"), c.Args().Slice())
		},
	}
}

func defaultLocalGatewayURL() string {
	cfg := config.LoadConfig()
	host := cfg.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d", host, cfg.Port)
}

func runUnban(w io.Writer, addr string, all bool, args []string) error {
	if all && len(args) > 0 {
		return cli.Exit("usage: unban [--all | <ip|cidr|loopback>]", 2)
	}
	if len(args) > 1 {
		return cli.Exit("usage: unban [--all | <ip|cidr|loopback>]", 2)
	}
	if addr == "" {
		addr = defaultLocalGatewayURL()
	}
	addr = strings.TrimRight(addr, "/")

	database, err := openGatewayDatabase()
	if err != nil {
		return err
	}
	defer database.Close()
	repo := db.NewRepo(database)

	if !all && len(args) == 0 {
		return printActiveBans(w, repo, addr)
	}

	if all {
		clearedDB, err := repo.UnblockAllIPs()
		if err != nil {
			return fmt.Errorf("clear database blocklist: %w", err)
		}
		liveOK := callLiveUnban(addr, "all=true")
		fmt.Fprintf(w, "Cleared %d database blocklist entries (live gateway synced: %v).\n", clearedDB, liveOK)
		return nil
	}

	target := strings.TrimSpace(args[0])
	if target != "loopback" && !strings.Contains(target, "/") {
		if _, err := netip.ParseAddr(target); err != nil {
			return cli.Exit(fmt.Sprintf("invalid ip %q", target), 2)
		}
		if err := repo.UnblockIP(target); err != nil {
			return fmt.Errorf("unblock %s in database: %w", target, err)
		}
	} else if strings.Contains(target, "/") {
		if _, err := netip.ParsePrefix(target); err != nil {
			return cli.Exit(fmt.Sprintf("invalid cidr %q", target), 2)
		}
	}

	liveOK := callLiveUnban(addr, "ip="+url.QueryEscape(target))
	fmt.Fprintf(w, "Unbanned %s (live gateway synced: %v).\n", target, liveOK)
	return nil
}

func printActiveBans(w io.Writer, repo *db.Repo, addr string) error {
	entries, err := repo.ListBlockedIPs()
	if err != nil {
		return err
	}
	seen := make(map[string]db.BlockedIPEntry, len(entries))
	for _, e := range entries {
		if e.Source == "" {
			e.Source = "manual"
		}
		seen[e.IP] = e
	}
	for _, live := range fetchLiveBans(addr) {
		if _, ok := seen[live.IP]; !ok {
			seen[live.IP] = live
		}
	}
	if len(seen) == 0 {
		fmt.Fprintln(w, "No active IP bans.")
		return nil
	}
	for _, e := range seen {
		src := e.Source
		if src == "" {
			src = "manual"
		}
		if e.ExpiresAt != "" {
			fmt.Fprintf(w, "%s\tsource=%s\texpires=%s\treason=%s\n", e.IP, src, e.ExpiresAt, e.Reason)
		} else {
			fmt.Fprintf(w, "%s\tsource=%s\treason=%s\n", e.IP, src, e.Reason)
		}
	}
	return nil
}

func fetchLiveBans(baseURL string) []db.BlockedIPEntry {
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/blocked-ips", nil)
	if err != nil {
		return nil
	}
	req.Header.Set(auth.CLITokenHeader, auth.CLIToken())
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil
	}
	var payload struct {
		Blocked []db.BlockedIPEntry `json:"blocked"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	return payload.Blocked
}

func callLiveUnban(baseURL, query string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest(http.MethodDelete, baseURL+"/api/blocked-ips?"+query, nil)
	if err != nil {
		return false
	}
	req.Header.Set(auth.CLITokenHeader, auth.CLIToken())
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK
}
