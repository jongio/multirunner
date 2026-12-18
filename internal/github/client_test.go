package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/google/go-github/v66/github"

	"github.com/GerardSmit/multirunner/internal/config"
)

// newTestClient points a Client at an httptest server.
func newTestClient(t *testing.T, server *httptest.Server, scope config.Scope, owner, repo string) *Client {
	t.Helper()
	ghc := github.NewClient(nil)
	base, err := url.Parse(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	ghc.BaseURL = base
	return &Client{gh: ghc, scope: scope, owner: owner, repo: repo}
}

func TestGenerateJITConfig_Scopes(t *testing.T) {
	cases := []struct {
		name     string
		scope    config.Scope
		owner    string
		repo     string
		wantPath string
	}{
		{"repo", config.ScopeRepo, "octo", "hello", "/repos/octo/hello/actions/runners/generate-jitconfig"},
		{"org", config.ScopeOrg, "myorg", "", "/orgs/myorg/actions/runners/generate-jitconfig"},
		{"enterprise", config.ScopeEnterprise, "myent", "", "/enterprises/myent/actions/runners/generate-jitconfig"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				if r.URL.Path != tc.wantPath {
					t.Errorf("path = %s, want %s", r.URL.Path, tc.wantPath)
				}
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &gotBody)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"encoded_jit_config": "BASE64BLOB",
					"runner":             map[string]any{"id": 42, "name": tc.owner + "-runner"},
				})
			}))
			defer srv.Close()

			c := newTestClient(t, srv, tc.scope, tc.owner, tc.repo)
			out, err := c.GenerateJITConfig(context.Background(), JITConfigRequest{
				Name:          "runner-1",
				RunnerGroupID: 1,
				Labels:        []string{"self-hosted", "linux"},
				WorkFolder:    "_work",
			})
			if err != nil {
				t.Fatalf("GenerateJITConfig: %v", err)
			}
			if out.EncodedJITConfig != "BASE64BLOB" {
				t.Errorf("EncodedJITConfig = %q", out.EncodedJITConfig)
			}
			if out.Runner.ID != 42 {
				t.Errorf("Runner.ID = %d, want 42", out.Runner.ID)
			}
			if gotBody["name"] != "runner-1" {
				t.Errorf("body name = %v", gotBody["name"])
			}
			if gotBody["work_folder"] != "_work" {
				t.Errorf("body work_folder = %v", gotBody["work_folder"])
			}
			labels, ok := gotBody["labels"].([]any)
			if !ok || len(labels) != 2 {
				t.Errorf("body labels = %v", gotBody["labels"])
			}
		})
	}
}

func TestGenerateJITConfig_EmptyConfigErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"encoded_jit_config": ""})
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeOrg, "myorg", "")
	if _, err := c.GenerateJITConfig(context.Background(), JITConfigRequest{Name: "r", RunnerGroupID: 1}); err == nil {
		t.Fatal("expected error on empty encoded_jit_config")
	}
}

func TestCreateRegistrationToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/orgs/myorg/actions/runners/registration-token" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "REGTOKEN"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeOrg, "myorg", "")
	tok, err := c.CreateRegistrationToken(context.Background())
	if err != nil {
		t.Fatalf("CreateRegistrationToken: %v", err)
	}
	if tok != "REGTOKEN" {
		t.Errorf("token = %q", tok)
	}
}

func TestDeleteRunner(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeOrg, "myorg", "")
	if err := c.DeleteRunner(context.Background(), 42); err != nil {
		t.Fatalf("DeleteRunner: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("method = %s", gotMethod)
	}
	if gotPath != "/orgs/myorg/actions/runners/42" {
		t.Errorf("path = %s", gotPath)
	}
}

func TestQueuedJobLabels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/hello/actions/runs":
			status := r.URL.Query().Get("status")
			if status != "" && status != "queued" && status != "in_progress" && status != "pending" {
				t.Errorf("status query = %q", status)
			}
			if status == "in_progress" || status == "pending" {
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{{
					"id": 101, "path": ".github/workflows/build.yml",
					"event":            "workflow_dispatch",
					"head_branch":      "main",
					"status":           "queued",
					"triggering_actor": map[string]any{"login": "octocat"},
				}},
			})
		case "/repos/octo/hello/actions/runs/101/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{
					{"status": "queued", "labels": []string{"self-hosted", "linux", "x64"}},
					{"status": "completed", "labels": []string{"self-hosted", "windows"}},
				},
			})
		default:
			t.Errorf("unexpected path = %s", r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	labels, err := c.QueuedJobLabels(context.Background())
	if err != nil {
		t.Fatalf("QueuedJobLabels: %v", err)
	}
	if len(labels) != 1 || len(labels[0]) != 3 || labels[0][1] != "linux" {
		t.Fatalf("labels = %#v", labels)
	}
}

func TestQueuedWorkflowJobsCarriesAuthorizationMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/hello/actions/runs":
			if r.URL.Query().Get("status") == "in_progress" {
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{{
					"id": 101, "path": ".github/workflows/build.yml",
					"event":            "workflow_dispatch",
					"head_branch":      "main",
					"status":           "queued",
					"triggering_actor": map[string]any{"login": "octocat"},
				}},
			})
		case "/repos/octo/hello/actions/runs/101/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{{
					"status": "queued", "labels": []string{"container-build"},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	jobs, err := c.QueuedWorkflowJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs = %#v", jobs)
	}
	job := jobs[0]
	if job.WorkflowPath != ".github/workflows/build.yml" ||
		job.Event != "workflow_dispatch" || job.Actor != "octocat" ||
		job.Ref != "main" || job.Status != "queued" {
		t.Fatalf("authorization metadata = %#v", job)
	}
}

func TestResolveQueuedJobUsesWorkflowRunMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/octo/hello/actions/runs/101" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 101, "path": ".github/workflows/build.yml",
			"event":            "workflow_dispatch",
			"head_branch":      "main",
			"status":           "queued",
			"triggering_actor": map[string]any{"login": "octocat"},
		})
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	job, err := c.ResolveQueuedJob(context.Background(), "octo/hello", 101, []string{"container-build"})
	if err != nil {
		t.Fatal(err)
	}
	if job.Client != c || job.WorkflowPath != ".github/workflows/build.yml" ||
		job.Event != "workflow_dispatch" || job.Actor != "octocat" ||
		job.Ref != "main" || job.Status != "queued" ||
		len(job.Labels) != 1 || job.Labels[0] != "container-build" {
		t.Fatalf("resolved job = %#v", job)
	}
}

func TestResolveQueuedJobRejectsInvalidRunID(t *testing.T) {
	c := &Client{scope: config.ScopeRepo, owner: "octo", repo: "hello"}
	if _, err := c.ResolveQueuedJob(context.Background(), "octo/hello", 0, nil); err == nil {
		t.Fatal("zero workflow run id was accepted")
	}
}

func TestResolveQueuedJobUsesWebhookRepositoryForOrgClient(t *testing.T) {
	var requestedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 42, "path": ".github/workflows/build.yml",
			"event":            "workflow_dispatch",
			"head_branch":      "main",
			"status":           "in_progress",
			"triggering_actor": map[string]any{"login": "octocat"},
		})
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeOrg, "octo", "")
	if _, err := c.ResolveQueuedJob(context.Background(), "octo/repo", 42, nil); err != nil {
		t.Fatal(err)
	}
	if requestedPath != "/repos/octo/repo/actions/runs/42" {
		t.Fatalf("workflow run metadata path = %q", requestedPath)
	}
}

func TestResolveQueuedJobRejectsInactiveOrUnattributedRun(t *testing.T) {
	for name, payload := range map[string]string{
		"inactive":                 `{"id":101,"status":"completed","triggering_actor":{"login":"octocat"}}`,
		"missing triggering actor": `{"id":101,"status":"queued","actor":{"login":"octocat"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, payload)
			}))
			defer srv.Close()
			c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
			if _, err := c.ResolveQueuedJob(context.Background(), "octo/hello", 101, nil); err == nil {
				t.Fatal("unsafe workflow run was accepted")
			}
		})
	}
}

func TestQueuedJobLabelsPaginatesRunsAndJobsAndChecksActiveRuns(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		switch r.URL.Path {
		case "/repos/octo/hello/actions/runs":
			switch {
			case r.URL.Query().Get("status") == "queued" && page == "":
				w.Header().Set("Link", "<"+srv.URL+r.URL.Path+"?status=queued&per_page=100&page=2>; rel=\"next\"")
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{{"id": 101}}})
			case r.URL.Query().Get("status") == "queued" && page == "2":
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{{"id": 102}}})
			case r.URL.Query().Get("status") == "in_progress":
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{{"id": 201}}})
			case r.URL.Query().Get("status") == "pending":
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{{"id": 301}}})
			case r.URL.Query().Get("status") == "" && page == "":
				_, _ = io.WriteString(w, `{"workflow_runs":[]}`)
			default:
				t.Errorf("unexpected runs query = %q", r.URL.RawQuery)
			}
		case "/repos/octo/hello/actions/runs/101/jobs":
			if page == "" {
				w.Header().Set("Link", "<"+srv.URL+r.URL.Path+"?filter=latest&per_page=100&page=2>; rel=\"next\"")
				_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{
					{"status": "queued", "labels": []string{"self-hosted", "first-page"}},
				}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{
					{"status": "queued", "labels": []string{"self-hosted", "second-page"}},
				}})
			}
		case "/repos/octo/hello/actions/runs/102/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{}})
		case "/repos/octo/hello/actions/runs/201/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{
				{"status": "queued", "labels": []string{"self-hosted", "active-run"}},
			}})
		case "/repos/octo/hello/actions/runs/301/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{
				{"status": "queued", "labels": []string{"self-hosted", "pending-run"}},
			}})
		default:
			t.Errorf("unexpected path = %s", r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	labels, err := c.QueuedJobLabels(context.Background())
	if err != nil {
		t.Fatalf("QueuedJobLabels: %v", err)
	}
	if len(labels) != 4 {
		t.Fatalf("labels = %#v, want jobs from two job pages, one active run, and one pending run", labels)
	}
	if labels[0][1] != "first-page" || labels[1][1] != "second-page" ||
		labels[2][1] != "active-run" || labels[3][1] != "pending-run" {
		t.Fatalf("labels arrived in wrong order: %#v", labels)
	}
}

func TestQueuedWorkflowJobs_UnfilteredWhenFilteredEmpty(t *testing.T) {
	var (
		unfilteredCalls int
		srv             *httptest.Server
	)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/hello/actions/runs":
			status := r.URL.Query().Get("status")
			if status != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			unfilteredCalls++
			if got := r.URL.Query().Get("per_page"); got != "100" {
				t.Errorf("unfiltered per_page = %q, want 100", got)
			}
			if got := r.URL.Query().Get("page"); got != "" {
				t.Errorf("unfiltered query must stay on page 1, got page=%q", got)
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Link", "<"+srv.URL+r.URL.Path+"?per_page=100&page=2>; rel=\"next\"")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{
					{
						"id":     999,
						"status": "completed",
					},
					{
						"id":               50078710727,
						"path":             ".github/workflows/ci.yml",
						"event":            "push",
						"head_branch":      "main",
						"status":           "queued",
						"triggering_actor": map[string]any{"login": "octocat"},
					},
				},
			})
		case "/repos/octo/hello/actions/runs/50078710727/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{
					{"status": "queued", "labels": []string{"self-hosted", "windows", "x64"}},
				},
			})
		case "/repos/octo/hello/actions/runs/999/jobs":
			t.Errorf("unexpected jobs request for completed run 999")
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected path = %s", r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	jobs, err := c.QueuedWorkflowJobs(context.Background())
	if err != nil {
		t.Fatalf("QueuedWorkflowJobs: %v", err)
	}
	if unfilteredCalls != 1 {
		t.Fatalf("unfilteredCalls = %d, want 1", unfilteredCalls)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs = %#v, want 1", jobs)
	}
	if jobs[0].WorkflowPath != ".github/workflows/ci.yml" ||
		jobs[0].Actor != "octocat" ||
		jobs[0].Status != "queued" ||
		len(jobs[0].Labels) != 3 || jobs[0].Labels[1] != "windows" {
		t.Fatalf("job = %#v", jobs[0])
	}
}

func TestQueuedWorkflowJobs_UnfilteredActiveStatuses(t *testing.T) {
	activeStatuses := []string{"queued", "in_progress", "pending", "waiting", "requested", "action_required"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/hello/actions/runs":
			if r.URL.Query().Get("status") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			runs := make([]map[string]any, 0, len(activeStatuses)+2)
			for i, st := range activeStatuses {
				runs = append(runs, map[string]any{
					"id":     int64(100 + i),
					"status": st,
				})
			}
			runs = append(runs,
				map[string]any{"id": int64(900), "status": "completed"},
				map[string]any{"id": int64(901), "status": ""},
			)
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})
		default:
			if r.URL.Path == "/repos/octo/hello/actions/runs/900/jobs" || r.URL.Path == "/repos/octo/hello/actions/runs/901/jobs" {
				t.Errorf("unexpected jobs request for inactive run: %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{
					{"status": "queued", "labels": []string{"self-hosted"}},
				},
			})
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	jobs, err := c.QueuedWorkflowJobs(context.Background())
	if err != nil {
		t.Fatalf("QueuedWorkflowJobs: %v", err)
	}
	if len(jobs) != len(activeStatuses) {
		t.Fatalf("got %d jobs, want %d (%#v)", len(jobs), len(activeStatuses), jobs)
	}
	for i, want := range activeStatuses {
		if jobs[i].Status != want {
			t.Errorf("jobs[%d].Status = %q, want %q", i, jobs[i].Status, want)
		}
	}
}

func TestQueuedWorkflowJobs_PartialFilteredResults(t *testing.T) {
	const path = "/repos/example-org/sample-repo/actions/runs"
	recent := []map[string]any{{"id": 101, "status": "pending"}}
	for id := 1; id <= 21; id++ {
		recent = append(recent, map[string]any{"id": id, "status": "completed"})
	}
	recent = append(recent, map[string]any{"id": 102, "status": "queued"}) // Position 23.

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case path:
			switch r.URL.Query().Get("status") {
			case "pending":
				_, _ = io.WriteString(w, `{"workflow_runs":[{"id":101,"status":"pending","head_branch":"main"}]}`)
			case "":
				limit, err := strconv.Atoi(r.URL.Query().Get("per_page"))
				if err != nil || limit <= 0 {
					http.Error(w, "invalid per_page", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": recent[:min(limit, len(recent))]})
			default:
				_, _ = io.WriteString(w, `{"workflow_runs":[]}`)
			}
		case path + "/101/jobs", path + "/102/jobs":
			_, _ = io.WriteString(w, `{"jobs":[{"status":"queued","labels":["self-hosted"]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "example-org", "sample-repo")
	jobs, err := c.QueuedWorkflowJobs(context.Background())
	if err != nil {
		t.Fatalf("QueuedWorkflowJobs: %v", err)
	}
	if len(jobs) != 2 || jobs[0].Status != "pending" || jobs[0].Ref != "main" || jobs[1].Status != "queued" {
		t.Fatalf("jobs = %#v, want filtered pending run and queued run at position 23 exactly once", jobs)
	}
}

func TestQueuedWorkflowJobs_UnfilteredErrorAfterFilteredMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/example-org/sample-repo/actions/runs" {
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("status") {
		case "pending":
			_, _ = io.WriteString(w, `{"workflow_runs":[{"id":101,"status":"pending"}]}`)
		case "":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			_, _ = io.WriteString(w, `{"workflow_runs":[]}`)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "example-org", "sample-repo")
	jobs, err := c.QueuedWorkflowJobs(context.Background())
	var apiErr *github.ErrorResponse
	if jobs != nil || !errors.As(err, &apiErr) || apiErr.Response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("jobs = %#v, err = %v, want no jobs and wrapped 503", jobs, err)
	}
}

func TestQueuedWorkflowJobs_UnfilteredUsesETagCache(t *testing.T) {
	var (
		unfiltered200 int
		unfiltered304 int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/octo/hello/actions/runs" {
			http.NotFound(w, r)
			return
		}
		status := r.URL.Query().Get("status")
		etag := `"runs-` + status + `-v1"`
		if r.Header.Get("If-None-Match") == etag {
			if status == "" {
				unfiltered304++
			}
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if status == "" {
			unfiltered200++
		}
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
	}))
	defer srv.Close()

	c, _ := newETagTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	if jobs, err := c.QueuedWorkflowJobs(context.Background()); err != nil || len(jobs) != 0 {
		t.Fatalf("poll 1: jobs=%#v err=%v", jobs, err)
	}
	if jobs, err := c.QueuedWorkflowJobs(context.Background()); err != nil || len(jobs) != 0 {
		t.Fatalf("poll 2: jobs=%#v err=%v", jobs, err)
	}
	if unfiltered200 != 1 || unfiltered304 != 1 {
		t.Fatalf("unfiltered counts = (200:%d, 304:%d), want (1, 1)", unfiltered200, unfiltered304)
	}
}

func TestPATTransportSetsAuth(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tr := &patTransport{token: "ghp_secret", base: http.DefaultTransport, origin: originOf(t, srv.URL)}
	client := &http.Client{Transport: tr}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer ghp_secret" {
		t.Errorf("Authorization = %q, want Bearer ghp_secret", gotAuth)
	}
}

// originOf reduces an httptest URL to the scheme://host form the transports
// compare against.
func originOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Scheme + "://" + u.Host
}

// TestPATTransportDropsAuthCrossOrigin proves a redirect to another host does not
// carry the credential. http.Client strips Authorization across origins, but a
// RoundTripper runs per hop and would re-add it, which is exactly the leak this
// guards.
func TestPATTransportDropsAuthCrossOrigin(t *testing.T) {
	var otherAuth string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherAuth = r.Header.Get("Authorization")
	}))
	defer other.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/stolen", http.StatusFound)
	}))
	defer api.Close()

	tr := &patTransport{token: "ghp_secret", base: http.DefaultTransport, origin: originOf(t, api.URL)}
	resp, err := (&http.Client{Transport: tr}).Get(api.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if otherAuth != "" {
		t.Errorf("credential leaked to the redirect target: %q", otherAuth)
	}
}

// TestApiOrigin pins where each configured host lets credentials go.
func TestApiOrigin(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "https://api.github.com"},
		{"https://github.com", "https://api.github.com"},
		{"https://ghes.example.com", "https://ghes.example.com"},
		{"https://ghes.example.com/", "https://ghes.example.com"},
	}
	for _, tc := range cases {
		got, err := apiOrigin(tc.in)
		if err != nil {
			t.Fatalf("apiOrigin(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("apiOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := apiOrigin("://nonsense"); err == nil {
		t.Error("expected an error for an unparseable github.url")
	}
}

func TestRunnersPath(t *testing.T) {
	c := &Client{scope: config.Scope("bogus")}
	if _, err := c.runnersPath("x"); err == nil {
		t.Fatal("expected error for unsupported scope")
	}
}

func TestActionsEnabled(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"enabled", `{"enabled":true}`, true},
		{"disabled", `{"enabled":false}`, false},
		// An omitted field must read as disabled, not as a silent "true".
		{"omitted", `{}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, tc.body); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer srv.Close()

			c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
			got, err := c.ActionsEnabled(context.Background())
			if err != nil {
				t.Fatalf("ActionsEnabled: %v", err)
			}
			if want := "/repos/octo/hello/actions/permissions"; gotPath != want {
				t.Errorf("path = %q, want %q", gotPath, want)
			}
			if got != tc.want {
				t.Errorf("enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestActionsEnabledRequiresRepoScope pins that org and enterprise clients are
// rejected rather than silently querying /repos//actions/permissions.
func TestActionsEnabledRequiresRepoScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL.Path)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeOrg, "myorg", "")
	if _, err := c.ActionsEnabled(context.Background()); err == nil {
		t.Fatal("want error for org-scoped client, got nil")
	}
}

// TestDeleteRunnerNotFound pins the race with GitHub's own cleanup: an ephemeral
// runner that finished its job is already deregistered, so callers doing
// best-effort cleanup need to tell that apart from a real failure.
func TestDeleteRunnerNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	err := c.DeleteRunner(context.Background(), 42)
	if !errors.Is(err, ErrRunnerNotFound) {
		t.Fatalf("DeleteRunner error = %v, want ErrRunnerNotFound", err)
	}
}

// TestDeleteRunnerServerErrorIsNotNotFound pins that only 404 is treated as
// "already gone". A 500 must stay a real failure so it gets logged.
func TestDeleteRunnerServerErrorIsNotNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, config.ScopeRepo, "octo", "hello")
	err := c.DeleteRunner(context.Background(), 42)
	if err == nil {
		t.Fatal("want error on 500")
	}
	if errors.Is(err, ErrRunnerNotFound) {
		t.Fatalf("500 reported as ErrRunnerNotFound: %v", err)
	}
}
