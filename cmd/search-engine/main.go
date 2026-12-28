package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"search-engine/internal/crawler"
	"search-engine/internal/demo"
	"search-engine/internal/ingest"
	"search-engine/pkg/engine"
	"search-engine/server"
)

const version = "1.0.0-dev"

type app struct {
	configPath string
	dataDir    string
	endpoint   string
	format     string
	cfg        server.Config
}

type operation func(context.Context, *engine.Engine, []string) (any, error)
type remoteCall func([]string) (string, any)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := root().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "search-engine:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	a := &app{}
	command := &cobra.Command{Use: "search-engine", Short: "A lightweight, self-hosted full-text search engine", SilenceUsage: true, SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if a.configPath == "" {
				a.configPath = os.Getenv("SEARCH_CONFIG")
			}
			cfg, err := server.LoadConfig(a.configPath)
			if err != nil {
				return err
			}
			if a.dataDir != "" {
				cfg.DataDir = a.dataDir
			}
			if a.endpoint == "" {
				a.endpoint = os.Getenv("SEARCH_SERVER")
			}
			if a.format != "text" && a.format != "json" {
				return errors.New("--format must be text or json")
			}
			a.cfg = cfg
			return cfg.Validate()
		}}
	command.PersistentFlags().StringVar(&a.configPath, "config", "", "JSON configuration file")
	command.PersistentFlags().StringVar(&a.dataDir, "data-dir", "", "Local directory for index.db")
	command.PersistentFlags().StringVar(&a.endpoint, "server", "", "Use a running server URL and SEARCH_API_KEY")
	command.PersistentFlags().StringVar(&a.format, "format", "text", "Output format (text or json)")
	command.AddCommand(a.serve(), a.indexCommands(), a.ingestCommands(), a.documentCommands(), a.query(), a.crawl(), a.jobs(), a.auth(), a.backup(),
		a.command("stats <index>", "Inspect index statistics", 1, http.MethodGet, func(v []string) (string, any) { return route(v[0]) + "/stats", nil }, func(ctx context.Context, e *engine.Engine, v []string) (any, error) { return e.Statistics(ctx, v[0]) }),
		a.command("demo", "Load three original demo collections into new indexes", 0, "", nil, func(ctx context.Context, e *engine.Engine, _ []string) (any, error) {
			return "Demo collections loaded", demo.Load(ctx, e)
		}),
		&cobra.Command{Use: "version", Args: cobra.NoArgs, Run: func(cmd *cobra.Command, _ []string) { fmt.Fprintln(cmd.OutOrStdout(), version) }},
		a.benchmark(), a.evaluate(),
	)
	return command
}

func (a *app) open() (*engine.Engine, error) {
	return engine.Open(filepath.Join(a.cfg.DataDir, "index.db"))
}

func (a *app) command(use, short string, count int, method string, remote remoteCall, local operation) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(count), RunE: func(cmd *cobra.Command, args []string) error {
		var output any
		var err error
		if a.endpoint != "" {
			if remote == nil {
				return errors.New("this command requires local mode (unset SEARCH_SERVER and omit --server)")
			}
			p, data := remote(args)
			output, err = a.request(cmd.Context(), method, p, data)
		} else {
			if local == nil {
				return errors.New("this command requires --server")
			}
			e, openErr := a.open()
			if openErr != nil {
				return openErr
			}
			defer e.Close()
			output, err = local(cmd.Context(), e, args)
		}
		if err != nil {
			return err
		}
		return a.print(cmd.OutOrStdout(), output)
	}}
}

func route(id string) string { return "/api/v1/indexes/" + url.PathEscape(id) }

func (a *app) request(ctx context.Context, method, p string, data any) (json.RawMessage, error) {
	base, err := url.Parse(a.endpoint)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Path != "" && base.Path != "/" || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("server must be an HTTP(S) origin")
	}
	if base.Scheme == "http" && base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1" && base.Hostname() != "::1" {
		return nil, errors.New("use HTTPS for a non-loopback server")
	}
	token := os.Getenv("SEARCH_API_KEY")
	if token == "" {
		return nil, errors.New("set SEARCH_API_KEY for server-connected mode")
	}
	var body io.Reader
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base.String(), "/")+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := ingest.ReadLimited(res.Body, 64<<20)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		var problem struct{ Error struct{ Message string } }
		_ = json.Unmarshal(raw, &problem)
		return nil, fmt.Errorf("server returned HTTP %d %s", res.StatusCode, problem.Error.Message)
	}
	if len(raw) == 0 {
		return json.RawMessage("null"), nil
	}
	if !json.Valid(raw) {
		return nil, errors.New("server returned invalid JSON")
	}
	return raw, nil
}

func (a *app) print(w io.Writer, output any) error {
	if output == nil {
		return nil
	}
	if a.format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(output)
	}
	switch v := output.(type) {
	case string:
		fmt.Fprintln(w, v)
	case []engine.Index:
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tNAME\tDOCUMENTS\tTERMS")
		for _, m := range v {
			fmt.Fprintf(table, "%s\t%s\t%d\t%d\n", m.ID, m.Name, m.Documents, m.Terms)
		}
		return table.Flush()
	case []engine.Document:
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tTITLE\tSOURCE")
		for _, d := range v {
			fmt.Fprintf(table, "%s\t%s\t%s\n", d.ID, d.Title, d.Source)
		}
		return table.Flush()
	case engine.Result:
		fmt.Fprintf(w, "%d results (%.2f ms)\n", v.Total, v.DurationMS)
		for _, hit := range v.Hits {
			fmt.Fprintf(w, "%.4f  %s [%s]\n", hit.Score, hit.Document.Title, hit.Document.ID)
			for _, fragment := range hit.Snippet {
				fmt.Fprint(w, fragment.Text)
			}
			fmt.Fprintln(w)
			for _, c := range hit.Explanation {
				fmt.Fprintf(w, "  %s.%s  tf=%d df=%d score=%.4f\n", c.Field, c.Term, c.Frequency, c.DocumentFrequency, c.Score)
			}
		}
	default:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	return nil
}

func (a *app) serve() *cobra.Command {
	var address string
	cmd := &cobra.Command{Use: "serve", Short: "Start the REST API and embedded web interface", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if a.endpoint != "" {
			return errors.New("serve requires local mode")
		}
		cfg := a.cfg
		if address != "" {
			cfg.Address = address
		}
		if err := cfg.Validate(); err != nil {
			return err
		}
		var level slog.Level
		if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
			return err
		}
		logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level}))
		e, err := a.open()
		if err != nil {
			return err
		}
		defer e.Close()
		jobs, err := crawler.NewJobs(cmd.Context(), e, cfg.CrawlPolicy(), cfg.CrawlWorkers)
		if err != nil {
			return err
		}
		defer jobs.Close()
		handler, err := server.New(e, jobs, cfg, logger)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", cfg.Address)
		if err != nil {
			return err
		}
		logger.Info("listening", "address", listener.Addr().String())
		return server.Serve(cmd.Context(), listener, handler)
	}}
	cmd.Flags().StringVar(&address, "address", "", "Listen address, for example 127.0.0.1:8080")
	return cmd
}

func (a *app) indexCommands() *cobra.Command {
	parent := &cobra.Command{Use: "index", Short: "Create, inspect and maintain indexes"}
	var description string
	var stem, stop bool
	var minLength int
	var searchable []string
	create := func(v []string) engine.Index {
		return engine.Index{ID: v[0], Description: description, Searchable: searchable, Analysis: engine.Analysis{Stemming: stem, StopWords: stop, MinLength: minLength}, Ranking: a.cfg.Ranking}
	}
	createCmd := a.command("create <index>", "Create an independent index", 1, http.MethodPost, func(v []string) (string, any) { return "/api/v1/indexes", create(v) }, func(ctx context.Context, e *engine.Engine, v []string) (any, error) { return e.Create(ctx, create(v)) })
	createCmd.Flags().StringVar(&description, "description", "", "Index description")
	createCmd.Flags().BoolVar(&stem, "stem", false, "Stem English words")
	createCmd.Flags().BoolVar(&stop, "stop-words", false, "Exclude English stop words from ordinary term search")
	createCmd.Flags().IntVar(&minLength, "min-length", 1, "Minimum ranked token length")
	createCmd.Flags().StringSliceVar(&searchable, "fields", nil, "Searchable fields")
	parent.AddCommand(createCmd, a.command("list", "List indexes", 0, http.MethodGet, func([]string) (string, any) { return "/api/v1/indexes", nil }, func(ctx context.Context, e *engine.Engine, _ []string) (any, error) { return e.Indexes(ctx) }))
	for _, action := range []string{"info", "export", "verify", "rebuild", "delete", "rename"} {
		var confirm bool
		count, method := 1, http.MethodGet
		switch action {
		case "verify", "rebuild":
			method = http.MethodPost
		case "delete":
			method = http.MethodDelete
		case "rename":
			count, method = 2, http.MethodPatch
		}
		cmd := a.command(action+" <index>"+map[bool]string{true: " <name>"}[action == "rename"], action+" an index", count, method, func(v []string) (string, any) {
			path := route(v[0])
			switch action {
			case "verify", "rebuild":
				path += "/" + action
			case "rename":
				return path, map[string]string{"name": v[1]}
			}
			if confirm {
				path += "?confirm=true"
			}
			return path, nil
		}, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
			switch action {
			case "verify":
				return "Index verified", e.Verify(ctx, v[0])
			case "rebuild":
				return "Index rebuilt", e.Rebuild(ctx, v[0])
			case "delete":
				return "Index deleted", e.DeleteIndex(ctx, v[0])
			case "rename":
				return e.Configure(ctx, v[0], &v[1], nil, nil)
			default:
				return e.Index(ctx, v[0])
			}
		})
		if action == "delete" || action == "rebuild" {
			confirmFlag(cmd, &confirm)
		}
		parent.AddCommand(cmd)
	}
	return parent
}

func confirmFlag(cmd *cobra.Command, allowed *bool) {
	cmd.Flags().BoolVar(allowed, "yes", false, "Confirm this operation")
	cmd.PreRunE = func(*cobra.Command, []string) error {
		if !*allowed {
			return errors.New("repeat with --yes to confirm")
		}
		return nil
	}
}

func (a *app) ingestCommands() *cobra.Command {
	parent := &cobra.Command{Use: "ingest", Short: "Extract text from local files and directories"}
	var maxFile int64
	var mappingPath string
	var options ingest.DirectoryOptions
	for _, kind := range []string{"file", "json", "directory"} {
		cmd := a.command(kind+" <index> <path>", "Ingest "+kind, 2, "", nil, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
			l := a.cfg.Extraction
			if maxFile > 0 {
				l.FileBytes = maxFile
			}
			var mapping ingest.Mapping
			if mappingPath != "" {
				f, err := os.Open(mappingPath)
				if err != nil {
					return nil, err
				}
				defer f.Close()
				raw, err := ingest.ReadLimited(f, 16<<10)
				if err != nil {
					return nil, err
				}
				if err = json.Unmarshal(raw, &mapping); err != nil {
					return nil, err
				}
			}
			progress := func(source string, err error) {
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", source, err)
				} else {
					fmt.Fprintln(os.Stderr, "Extracted", source)
				}
			}
			var report ingest.Report
			var err error
			if kind == "directory" {
				report, err = ingest.Directory(ctx, e, v[0], v[1], l, mapping, options, progress)
			} else {
				info, err := os.Stat(v[1])
				if err != nil {
					return nil, err
				}
				if !info.Mode().IsRegular() {
					return nil, errors.New("source must be a regular file")
				}
				name := filepath.Base(v[1])
				if kind == "json" && !strings.EqualFold(filepath.Ext(name), ".json") {
					return nil, errors.New("expected a .json file")
				}
				input := ingest.Input{Name: name, Source: name, SourceType: "file", Modified: info.ModTime().UTC(), Open: func() (io.ReadCloser, error) { return os.Open(v[1]) }}
				report, err = ingest.Run(ctx, e, v[0], []ingest.Input{input}, l, mapping, progress)
				if err != nil {
					return report, err
				}
				if len(report.Failures) > 0 {
					return report, errors.New(report.Failures[0].Error)
				}
				return report, nil
			}
			return report, err
		})
		cmd.Flags().Int64Var(&maxFile, "max-file-bytes", 0, "Override maximum file bytes")
		cmd.Flags().StringVar(&mappingPath, "mapping", "", "JSON field mapping file")
		if kind == "directory" {
			cmd.Flags().BoolVarP(&options.Recursive, "recursive", "r", false, "Visit subdirectories")
			cmd.Flags().BoolVar(&options.Hidden, "hidden", false, "Include hidden paths")
			cmd.Flags().BoolVar(&options.Sync, "sync", false, "Remove stale indexed documents after successful extraction")
			cmd.Flags().StringSliceVar(&options.Extensions, "extensions", nil, "Filter by extensions including the leading dot")
			cmd.Flags().StringSliceVar(&options.Exclude, "exclude", nil, "Exclude matching relative paths and names")
		}
		parent.AddCommand(cmd)
	}
	return parent
}

func (a *app) query() *cobra.Command {
	var o engine.SearchOptions
	cmd := a.command("query <index> <query>", "Search using lexical, phrase, Boolean, prefix or fuzzy terms", 2, http.MethodPost, func(v []string) (string, any) { o.Query = v[1]; return route(v[0]) + "/search", o }, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		o.Query = v[1]
		ctx, cancel := context.WithTimeout(ctx, time.Duration(a.cfg.QueryTimeoutMS)*time.Millisecond)
		defer cancel()
		return e.Search(ctx, v[0], o)
	})
	cmd.Flags().IntVar(&o.Limit, "limit", 20, "Results per page")
	cmd.Flags().IntVar(&o.Offset, "offset", 0, "Result offset")
	cmd.Flags().BoolVar(&o.Explain, "explain", false, "Show ranking contributions")
	cmd.Flags().BoolVar(&o.All, "all", false, "Use AND for adjacent terms")
	cmd.Flags().StringVar(&o.Sort, "sort", "relevance", "Sort by relevance, title, modified or indexed")
	return cmd
}

func (a *app) documentCommands() *cobra.Command {
	parent := &cobra.Command{Use: "documents", Short: "List, read and delete documents"}
	var offset int
	var source string
	list := a.command("list <index>", "List document metadata", 1, http.MethodGet, func(v []string) (string, any) {
		return route(v[0]) + "/documents?offset=" + strconv.Itoa(offset) + "&source=" + url.QueryEscape(source), nil
	}, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		return e.Documents(ctx, v[0], source, offset, 50)
	})
	list.Flags().IntVar(&offset, "offset", 0, "Skip this many documents")
	list.Flags().StringVar(&source, "source", "", "Filter by source prefix")
	parent.AddCommand(list, a.command("get <index> <id>", "Show extracted text and metadata", 2, http.MethodGet, func(v []string) (string, any) { return route(v[0]) + "/documents/" + url.PathEscape(v[1]), nil }, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		return e.Document(ctx, v[0], v[1])
	}))
	remove := a.command("delete <index> <id>", "Delete a document", 2, http.MethodDelete, func(v []string) (string, any) {
		return route(v[0]) + "/documents/" + url.PathEscape(v[1]) + "?confirm=true", nil
	}, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		return "Document deleted", e.Delete(ctx, v[0], v[1])
	})
	var confirm bool
	confirmFlag(remove, &confirm)
	parent.AddCommand(remove)
	return parent
}

func (a *app) crawl() *cobra.Command {
	var o crawler.Options
	cmd := a.command("crawl <index> <url>", "Crawl bounded same-origin HTML", 2, http.MethodPost, func(v []string) (string, any) { o.Seed = v[1]; return route(v[0]) + "/crawl", o }, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		o.Seed = v[1]
		var stats crawler.Progress
		err := crawler.Crawl(ctx, e, v[0], o, a.cfg.CrawlPolicy(), func(p crawler.Progress) error {
			stats = p
			fmt.Fprintf(os.Stderr, "Processed %d, indexed %d\n", p.Processed, p.Indexed)
			return nil
		})
		return stats, err
	})
	cmd.Flags().IntVar(&o.Depth, "depth", 1, "Maximum link depth")
	cmd.Flags().IntVar(&o.Pages, "pages", 25, "Maximum pages")
	cmd.Flags().IntVar(&o.DelayMS, "delay-ms", 500, "Minimum request interval")
	cmd.Flags().IntVar(&o.TimeoutMS, "timeout-ms", 5000, "Maximum request duration")
	return cmd
}

func (a *app) jobs() *cobra.Command {
	parent := &cobra.Command{Use: "jobs", Short: "Inspect server crawl jobs"}
	parent.AddCommand(a.command("list", "List jobs", 0, http.MethodGet, func([]string) (string, any) { return "/api/v1/jobs", nil }, nil))
	parent.AddCommand(a.command("get <job>", "Inspect a job", 1, http.MethodGet, func(v []string) (string, any) { return "/api/v1/jobs/" + url.PathEscape(v[0]), nil }, nil))
	parent.AddCommand(a.command("cancel <job>", "Cancel a job", 1, http.MethodPost, func(v []string) (string, any) { return "/api/v1/jobs/" + url.PathEscape(v[0]) + "/cancel", nil }, nil))
	return parent
}

func (a *app) auth() *cobra.Command {
	parent := &cobra.Command{Use: "auth", Short: "Manage hashed administrator credentials in local mode"}
	parent.AddCommand(a.command("create <label>", "Create and display a new administrator key", 1, "", nil, func(_ context.Context, e *engine.Engine, v []string) (any, error) {
		info, token, err := server.NewKey(e, v[0])
		if err != nil {
			return nil, err
		}
		if a.format == "json" {
			return map[string]any{"key": token, "info": info}, nil
		}
		return token, nil
	}))
	parent.AddCommand(a.command("list", "List key identifiers and labels", 0, "", nil, func(_ context.Context, e *engine.Engine, _ []string) (any, error) { return server.Keys(e) }))
	revoke := a.command("revoke <id>", "Revoke an administrator key", 1, "", nil, func(_ context.Context, e *engine.Engine, v []string) (any, error) {
		return "Key revoked", server.RevokeKey(e, v[0])
	})
	var confirm bool
	confirmFlag(revoke, &confirm)
	parent.AddCommand(revoke)
	return parent
}

func (a *app) backup() *cobra.Command {
	parent := &cobra.Command{Use: "backup", Short: "Create and validate consistent bbolt snapshots"}
	parent.AddCommand(a.command("create <file>", "Write a new snapshot file", 1, "", nil, func(ctx context.Context, e *engine.Engine, v []string) (any, error) {
		return "Backup created", e.Backup(ctx, v[0])
	}))
	parent.AddCommand(&cobra.Command{Use: "verify <file>", Short: "Check indexes in a backup", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, v []string) error {
		e, err := openSnapshot(v[0])
		if err != nil {
			return err
		}
		defer e.Close()
		indexes, err := e.Indexes(cmd.Context())
		if err != nil {
			return err
		}
		for _, m := range indexes {
			if err = e.Verify(cmd.Context(), m.ID); err != nil {
				return err
			}
		}
		return a.print(cmd.OutOrStdout(), indexes)
	}})
	parent.AddCommand(&cobra.Command{Use: "restore <file> <new-directory>", Short: "Restore a backup into a new directory", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, v []string) error {
		e, err := openSnapshot(v[0])
		if err != nil {
			return err
		}
		defer e.Close()
		indexes, err := e.Indexes(cmd.Context())
		if err != nil {
			return err
		}
		for _, m := range indexes {
			if err = e.Verify(cmd.Context(), m.ID); err != nil {
				return err
			}
		}
		if err = os.Mkdir(v[1], 0700); err != nil {
			return fmt.Errorf("restore requires a new destination directory: %w", err)
		}
		if err = e.Backup(cmd.Context(), filepath.Join(v[1], "index.db")); err != nil {
			return err
		}
		return a.print(cmd.OutOrStdout(), "Backup restored")
	}})
	return parent
}

func openSnapshot(path string) (*engine.Engine, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 4096 {
		return nil, errors.New("expected an existing database snapshot")
	}
	return engine.Open(path)
}
