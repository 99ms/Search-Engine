// Package server exposes the engine through a versioned HTTP API.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"search-engine/internal/crawler"
	"search-engine/internal/ingest"
	"search-engine/pkg/engine"
)

type Config struct {
	DataDir              string         `json:"data_dir"`
	Address              string         `json:"address"`
	Extraction           ingest.Limits  `json:"extraction"`
	UploadBytes          int64          `json:"upload_bytes"`
	QueryTimeoutMS       int            `json:"query_timeout_ms"`
	SearchConcurrency    int            `json:"search_concurrency"`
	ResultWindow         int            `json:"result_window"`
	RequestsPerSecond    int            `json:"requests_per_second"`
	CrawlWorkers         int            `json:"crawl_workers"`
	CrawlPages           int            `json:"crawl_pages"`
	CrawlUserAgent       string         `json:"crawl_user_agent"`
	InternalCrawlOrigins []string       `json:"internal_crawl_origins"`
	Analytics            bool           `json:"analytics"`
	LogLevel             string         `json:"log_level"`
	Ranking              engine.Ranking `json:"ranking"`
}

func Defaults() Config {
	return Config{DataDir: "./data", Address: "127.0.0.1:8080", Extraction: ingest.Defaults(), UploadBytes: 32 << 20, QueryTimeoutMS: 3000, SearchConcurrency: 8, ResultWindow: 1000, RequestsPerSecond: 40, CrawlWorkers: 1, CrawlPages: 100, LogLevel: "info", Ranking: engine.DefaultRanking()}
}

func LoadConfig(path string) (Config, error) {
	cfg := Defaults()
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return cfg, err
		}
		defer f.Close()
		if info, err := f.Stat(); err != nil || info.Size() > 1<<20 {
			return cfg, fmt.Errorf("configuration file is unavailable or too large")
		}
		d := json.NewDecoder(f)
		d.DisallowUnknownFields()
		if err = d.Decode(&cfg); err != nil {
			return cfg, err
		}
		if err = d.Decode(new(any)); !errors.Is(err, io.EOF) {
			return cfg, errors.New("expected one configuration object")
		}
	}
	for name, target := range map[string]*string{"SEARCH_DATA_DIR": &cfg.DataDir, "SEARCH_ADDRESS": &cfg.Address, "SEARCH_LOG_LEVEL": &cfg.LogLevel} {
		if value, ok := os.LookupEnv(name); ok {
			*target = value
		}
	}
	for name, target := range map[string]*int{"SEARCH_WORKERS": &cfg.Extraction.Workers, "SEARCH_QUERY_TIMEOUT_MS": &cfg.QueryTimeoutMS, "SEARCH_CRAWL_WORKERS": &cfg.CrawlWorkers} {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return cfg, fmt.Errorf("%s must be an integer", name)
			}
			*target = n
		}
	}
	if v, ok := os.LookupEnv("SEARCH_ANALYTICS"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("SEARCH_ANALYTICS must be boolean")
		}
		cfg.Analytics = b
	}
	return cfg, nil
}

func (c Config) CrawlPolicy() crawler.Policy {
	return crawler.Policy{InternalOrigins: c.InternalCrawlOrigins, UserAgent: c.CrawlUserAgent, MaxPages: c.CrawlPages}
}

func (c Config) Validate() error {
	if _, port, err := net.SplitHostPort(c.Address); err != nil || port == "" {
		return fmt.Errorf("%w: address must use host:port", engine.ErrInvalid)
	} else {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%w: invalid server port", engine.ErrInvalid)
		}
	}
	if strings.TrimSpace(c.DataDir) == "" || c.UploadBytes < 1024 || c.UploadBytes > 128<<20 || c.Extraction.FileBytes > c.UploadBytes || c.QueryTimeoutMS < 100 || c.QueryTimeoutMS > 5000 || c.SearchConcurrency < 1 || c.SearchConcurrency > 64 || c.ResultWindow < 1 || c.ResultWindow > 1000 || c.RequestsPerSecond < 1 || c.RequestsPerSecond > 1000 || c.CrawlWorkers < 1 || c.CrawlWorkers > 8 || c.CrawlPages < 1 || c.CrawlPages > 500 {
		return fmt.Errorf("%w: configuration limits out of range", engine.ErrInvalid)
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("%w: invalid log level", engine.ErrInvalid)
	}
	return errors.Join(c.Extraction.Validate(), crawler.ValidatePolicy(c.CrawlPolicy()), c.Ranking.Validate())
}
