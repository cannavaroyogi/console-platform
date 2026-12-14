// Package jenkins is a client for Jenkins Multibranch Pipelines (plan.md 7.5).
package jenkins

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"devconsole/internal/kv"
)

type Client struct {
	BaseURL  string
	User     string
	token    string
	http     *http.Client
	cache    kv.KV
	cacheTTL time.Duration
}

func New(baseURL, user, token, caFile string, cache kv.KV, ttl time.Duration) (*Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("jenkins CA: %w", err)
		}
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("jenkins CA: no certificates found")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), User: user, token: token,
		http:  &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		cache: cache, cacheTTL: ttl}, nil
}

// seg encodes a job name for a URL path. Multibranch branch names with "/"
// are encoded twice: release/2.8 → release%252F2.8.
func seg(name string) string {
	return url.PathEscape(url.PathEscape(name))
}

func (c *Client) jobPath(svc, job string) string {
	p := "/job/" + seg(svc)
	if job != "" {
		p += "/job/" + seg(job)
	}
	return p
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("jenkins: HTTP %d: %s", e.Status, e.Body) }

func (c *Client) do(ctx context.Context, method, path string, form url.Values) (*http.Response, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.User, c.token) // API token: no CSRF crumb needed
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, path string, v any, cacheKey string) error {
	if cacheKey != "" && c.cache != nil {
		if b, ok, _ := c.cache.Get(ctx, "jk:"+cacheKey); ok {
			return json.Unmarshal(b, v)
		}
	}
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if cacheKey != "" && c.cache != nil {
		_ = c.cache.Set(ctx, "jk:"+cacheKey, b, c.cacheTTL)
	}
	return json.Unmarshal(b, v)
}

func (c *Client) Ping(ctx context.Context) (string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/json?tree=mode", nil)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return resp.Header.Get("X-Jenkins"), nil
}

type BuildRef struct {
	Number    int    `json:"number"`
	Result    string `json:"result"`
	Timestamp int64  `json:"timestamp"`
	Duration  int64  `json:"duration"`
	Building  bool   `json:"building"`
}

type Job struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Class     string    `json:"_class"`
	Color     string    `json:"color"`
	LastBuild *BuildRef `json:"lastBuild"`
	Jobs      []Job     `json:"jobs,omitempty"`
	Category  string    `json:"category,omitempty"` // branch | pr | tag
}

const multibranchClass = "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject"

var tagRe = regexp.MustCompile(`^v?\d+(\.\d+)+`)

func categorize(name string) string {
	switch {
	case strings.HasPrefix(name, "PR-"), strings.HasPrefix(name, "MR-"):
		return "pr"
	case tagRe.MatchString(name):
		return "tag"
	}
	return "branch"
}

// Services lists Multibranch projects (one per service) with their branch jobs.
func (c *Client) Services(ctx context.Context) ([]Job, error) {
	var root struct {
		Jobs []Job `json:"jobs"`
	}
	tree := "jobs[name,url,_class,color,jobs[name,url,color,_class,lastBuild[number,result,timestamp,duration,building]]]"
	if err := c.getJSON(ctx, "/api/json?tree="+url.QueryEscape(tree), &root, "services"); err != nil {
		return nil, err
	}
	out := []Job{}
	for _, j := range root.Jobs {
		if j.Class != multibranchClass {
			continue
		}
		for i := range j.Jobs {
			j.Jobs[i].Category = categorize(j.Jobs[i].Name)
		}
		out = append(out, j)
	}
	return out, nil
}

// Jobs lists branches / PRs / tags of one service (uses the tags view if present).
func (c *Client) Jobs(ctx context.Context, svc string) ([]Job, error) {
	var res struct {
		Jobs []Job `json:"jobs"`
	}
	tree := "jobs[name,url,color,_class,lastBuild[number,result,timestamp,duration,building]]"
	if err := c.getJSON(ctx, c.jobPath(svc, "")+"/api/json?tree="+url.QueryEscape(tree), &res, "jobs:"+svc); err != nil {
		return nil, err
	}
	for i := range res.Jobs {
		res.Jobs[i].Category = categorize(res.Jobs[i].Name)
	}
	return res.Jobs, nil
}

type ParamDef struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Default any      `json:"default"`
	Choices []string `json:"choices,omitempty"`
	Desc    string   `json:"description"`
}

type JobDetail struct {
	Name   string     `json:"name"`
	URL    string     `json:"url"`
	Color  string     `json:"color"`
	Builds []BuildRef `json:"builds"`
	Params []ParamDef `json:"params"`
}

func (c *Client) Job(ctx context.Context, svc, job string) (*JobDetail, error) {
	var raw struct {
		Name     string     `json:"name"`
		URL      string     `json:"url"`
		Color    string     `json:"color"`
		Builds   []BuildRef `json:"builds"`
		Property []struct {
			ParameterDefinitions []struct {
				Name                  string   `json:"name"`
				Type                  string   `json:"type"`
				Description           string   `json:"description"`
				Choices               []string `json:"choices"`
				DefaultParameterValue *struct {
					Value any `json:"value"`
				} `json:"defaultParameterValue"`
			} `json:"parameterDefinitions"`
		} `json:"property"`
	}
	tree := "name,url,color,builds[number,result,timestamp,duration,building]{0,25},property[parameterDefinitions[name,type,description,choices,defaultParameterValue[value]]]"
	if err := c.getJSON(ctx, c.jobPath(svc, job)+"/api/json?tree="+url.QueryEscape(tree), &raw, ""); err != nil {
		return nil, err
	}
	d := &JobDetail{Name: raw.Name, URL: raw.URL, Color: raw.Color, Builds: raw.Builds, Params: []ParamDef{}}
	for _, p := range raw.Property {
		for _, pd := range p.ParameterDefinitions {
			def := ParamDef{Name: pd.Name, Type: pd.Type, Desc: pd.Description, Choices: pd.Choices}
			if pd.DefaultParameterValue != nil {
				def.Default = pd.DefaultParameterValue.Value
			}
			d.Params = append(d.Params, def)
		}
	}
	return d, nil
}

type Stage struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Status              string `json:"status"`
	StartTimeMillis     int64  `json:"startTimeMillis"`
	DurationMillis      int64  `json:"durationMillis"`
	PauseDurationMillis int64  `json:"pauseDurationMillis"`
}

type RunDescription struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Status          string  `json:"status"`
	StartTimeMillis int64   `json:"startTimeMillis"`
	DurationMillis  int64   `json:"durationMillis"`
	Stages          []Stage `json:"stages"`
	WaitingInput    bool    `json:"waiting_input"`
}

// Stages uses the Pipeline Stage View plugin (wfapi).
func (c *Client) Stages(ctx context.Context, svc, job string, n int) (*RunDescription, error) {
	var d RunDescription
	if err := c.getJSON(ctx, fmt.Sprintf("%s/%d/wfapi/describe", c.jobPath(svc, job), n), &d, ""); err != nil {
		return nil, err
	}
	d.WaitingInput = d.Status == "PAUSED_PENDING_INPUT"
	return &d, nil
}

// ProgressiveText returns console text from offset, the next offset and whether more data will come.
func (c *Client) ProgressiveText(ctx context.Context, svc, job string, n int, start int64) (string, int64, bool, error) {
	resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/%d/logText/progressiveText?start=%d", c.jobPath(svc, job), n, start), nil)
	if err != nil {
		return "", start, false, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", start, false, err
	}
	next, _ := strconv.ParseInt(resp.Header.Get("X-Text-Size"), 10, 64)
	if next == 0 {
		next = start + int64(len(b))
	}
	return string(b), next, resp.Header.Get("X-More-Data") == "true", nil
}

// Build triggers buildWithParameters and waits (up to ~60s) for the queue item
// to get a build number.
func (c *Client) Build(ctx context.Context, svc, job string, params map[string]string) (int, error) {
	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	path := c.jobPath(svc, job) + "/buildWithParameters"
	resp, err := c.do(ctx, http.MethodPost, path, form)
	if err != nil {
		var ae *APIError
		// Jobs without parameters reject buildWithParameters.
		if errors.As(err, &ae) && ae.Status == 400 {
			resp, err = c.do(ctx, http.MethodPost, c.jobPath(svc, job)+"/build", url.Values{})
		}
		if err != nil {
			return 0, err
		}
	}
	resp.Body.Close()
	_ = c.cache.Del(ctx, "jk:jobs:"+svc)
	_ = c.cache.Del(ctx, "jk:services")
	loc := resp.Header.Get("Location")
	if loc == "" {
		return 0, nil
	}
	u, err := url.Parse(loc)
	if err != nil {
		return 0, nil
	}
	qpath := strings.TrimRight(u.Path, "/") + "/api/json"
	if i := strings.Index(qpath, "/queue/item/"); i >= 0 {
		qpath = qpath[i:]
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var qi struct {
			Cancelled  bool `json:"cancelled"`
			Executable *struct {
				Number int `json:"number"`
			} `json:"executable"`
		}
		if err := c.getJSON(ctx, qpath, &qi, ""); err != nil {
			return 0, nil
		}
		if qi.Cancelled {
			return 0, errors.New("build was cancelled in the queue")
		}
		if qi.Executable != nil {
			return qi.Executable.Number, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	return 0, nil
}

func (c *Client) Abort(ctx context.Context, svc, job string, n int) error {
	resp, err := c.do(ctx, http.MethodPost, fmt.Sprintf("%s/%d/stop", c.jobPath(svc, job), n), url.Values{})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Scan triggers branch indexing of a Multibranch project.
func (c *Client) Scan(ctx context.Context, svc string) error {
	resp, err := c.do(ctx, http.MethodPost, c.jobPath(svc, "")+"/build?delay=0", url.Values{})
	if err != nil {
		return err
	}
	resp.Body.Close()
	_ = c.cache.Del(ctx, "jk:jobs:"+svc)
	return nil
}
