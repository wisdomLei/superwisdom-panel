package health

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Status string

const (
	StatusUnknown   Status = "unknown"
	StatusHealthy   Status = "healthy"
	StatusUnhealthy Status = "unhealthy"
)

type Result struct {
	Status     Status    `json:"status"`
	HTTPStatus int       `json:"httpStatus,omitempty"`
	LatencyMS  int64     `json:"latencyMs"`
	CheckedAt  time.Time `json:"checkedAt"`
	Error      string    `json:"error,omitempty"`
}

type Target struct {
	ID  string
	URL string
}

type Checker struct {
	timeout        time.Duration
	allowRemote    bool
	maxConcurrency int
	client         *http.Client
}

func New(timeout time.Duration, allowRemote bool) *Checker {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	checker := &Checker{
		timeout:        timeout,
		allowRemote:    allowRemote,
		maxConcurrency: 16,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DialContext:           checker.dialContext,
	}
	checker.client = &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return checker
}

func (c *Checker) Check(ctx context.Context, rawURL string) Result {
	result := Result{Status: StatusUnknown, CheckedAt: time.Now().UTC()}
	if strings.TrimSpace(rawURL) == "" {
		return result
	}

	target, err := c.validateURL(ctx, rawURL)
	if err != nil {
		result.Status = StatusUnhealthy
		result.Error = err.Error()
		return result
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		result.Status = StatusUnhealthy
		result.Error = "create health request"
		return result
	}
	request.Header.Set("User-Agent", "SuperWisdom-Panel-Health/1")
	request.Header.Set("Accept", "application/json, text/plain;q=0.8, */*;q=0.1")

	started := time.Now()
	response, err := c.client.Do(request)
	result.LatencyMS = time.Since(started).Milliseconds()
	result.CheckedAt = time.Now().UTC()
	if err != nil {
		result.Status = StatusUnhealthy
		result.Error = trimError(err)
		return result
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))

	result.HTTPStatus = response.StatusCode
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		result.Status = StatusHealthy
		return result
	}
	result.Status = StatusUnhealthy
	result.Error = fmt.Sprintf("health endpoint returned HTTP %d", response.StatusCode)
	return result
}

func (c *Checker) CheckAll(ctx context.Context, targets []Target) map[string]Result {
	results := make(map[string]Result, len(targets))
	if len(targets) == 0 {
		return results
	}

	limit := c.maxConcurrency
	if limit <= 0 {
		limit = 16
	}
	if limit > len(targets) {
		limit = len(targets)
	}

	type indexedTarget struct {
		index int
		item  Target
	}
	jobs := make(chan indexedTarget)
	type indexedResult struct {
		index  int
		result Result
	}
	finished := make(chan indexedResult, len(targets))

	var workers sync.WaitGroup
	for range limit {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range jobs {
				finished <- indexedResult{
					index:  job.index,
					result: c.Check(ctx, job.item.URL),
				}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for index, item := range targets {
			select {
			case jobs <- indexedTarget{index: index, item: item}:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		workers.Wait()
		close(finished)
	}()

	for item := range finished {
		results[targets[item.index].ID] = item.result
	}
	for _, item := range targets {
		if _, ok := results[item.ID]; !ok {
			results[item.ID] = Result{
				Status:    StatusUnknown,
				CheckedAt: time.Now().UTC(),
				Error:     "health check was cancelled",
			}
		}
	}
	return results
}

func (c *Checker) validateURL(ctx context.Context, rawURL string) (*url.URL, error) {
	if len(rawURL) > 2048 {
		return nil, errors.New("health URL is too long")
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("health URL is invalid")
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("health URL must use http or https")
	}
	if target.Hostname() == "" {
		return nil, errors.New("health URL must contain a host")
	}
	if target.User != nil {
		return nil, errors.New("health URL must not contain credentials")
	}

	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, target.Hostname())
	if err != nil {
		return nil, errors.New("health URL host could not be resolved")
	}
	if len(addresses) == 0 {
		return nil, errors.New("health URL host has no addresses")
	}
	for _, address := range addresses {
		if !c.allowedIP(address.IP) {
			return nil, errors.New("health URL resolves outside the allowed network")
		}
	}
	return target, nil
}

func (c *Checker) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: c.timeout, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, candidate := range addresses {
		if !c.allowedIP(candidate.IP) {
			continue
		}
		connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return connection, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("health target resolved outside the allowed network")
}

func (c *Checker) allowedIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	return c.allowRemote && ip.IsPrivate()
}

func trimError(err error) string {
	text := err.Error()
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}
