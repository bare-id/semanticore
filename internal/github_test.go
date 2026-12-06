package internal

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGithub(t *testing.T) {
	testmux := http.NewServeMux()
	testserver := httptest.NewServer(testmux)
	defer testserver.Close()

	github := NewGithubBackend("test-token", "my/testrepo", "semanticore/release")

	github.server = testserver.URL
	assert.Error(t, github.request(http.MethodGet, "notfound", http.StatusAccepted, nil, nil))
	assert.NoError(t, github.request(http.MethodGet, "notfound", http.StatusNotFound, nil, nil))

	testmux.HandleFunc("/repos/my/testrepo/testbody", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"foo": "bar"}`)
	})
	var body struct {
		Foo string `json:"foo"`
	}
	assert.NoError(t, github.request(http.MethodGet, "/testbody", http.StatusOK, nil, &body))
	assert.Equal(t, "bar", body.Foo)

	testmux.HandleFunc("/repos/my/testrepo/brokenbody", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `-invalidjson-`)
	})
	assert.Error(t, github.request(http.MethodGet, "/brokenbody", http.StatusOK, nil, &body))

	noMrs := true
	testmux.HandleFunc("/repos/my/testrepo/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, `{"number": 4}`)
			return
		}
		if noMrs {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		_, _ = fmt.Fprint(w, `[{
			"id": 123,
			"number": 3,
			"state": "open",
			"head": {
				"ref": "semanticore/release"
			}
		}]`)
	})

	num, err := github.findOpenMergeRequest()
	assert.ErrorIs(t, err, errNoMergeRequestFound)
	assert.Equal(t, 0, num)

	noMrs = false
	num, err = github.findOpenMergeRequest()
	assert.NoError(t, err)
	assert.Equal(t, 3, num)

	testmux.HandleFunc("/repos/my/testrepo/pulls/3", func(w http.ResponseWriter, r *http.Request) {})
	testmux.HandleFunc("/repos/my/testrepo/issues/3/labels", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, `[{"name":"keep-me"},{"name":"change::standard"}]`)
			return
		}

		var labels []string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&labels))
		assert.Equal(t, []string{"keep-me", "change::major"}, labels)
	})
	testmux.HandleFunc("/repos/my/testrepo/issues/4/labels", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, `[{"name":"manual"}]`)
			return
		}

		var labels []string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&labels))
		assert.Equal(t, []string{"manual", "change::major"}, labels)
	})
	assert.NoError(t, github.CloseMergeRequest())

	assert.NoError(t, github.MergeRequest("main", "Release v1.2.3", "release description", "tag1,tag2,change::major"))
	noMrs = true
	assert.NoError(t, github.MergeRequest("main", "Release v1.2.3", "release description", "tag1,tag2,change::major"))

	posts := 0
	testmux.HandleFunc("/repos/my/testrepo/git/refs", func(w http.ResponseWriter, r *http.Request) {
		posts++
		var body githubRefBody
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "refs/tags/v1.2.3", body.Ref)
		assert.Equal(t, "abc123", body.SHA)
		w.WriteHeader(http.StatusCreated)
	})
	assert.NoError(t, github.CreateTag("v1.2.3", "abc123"))

	testmux.HandleFunc("/repos/my/testrepo/releases", func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.WriteHeader(http.StatusCreated)
	})
	assert.NoError(t, github.CreateRelease("v1.2.3", "changelog"))
	assert.Equal(t, 2, posts)

	testmux.HandleFunc("/repos/my/testrepo/git/ref/tags/v1.0.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"object": {"sha": "abc123", "type": "commit"}}`)
	})
	testmux.HandleFunc("/repos/my/testrepo/git/ref/tags/v1.1.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"object": {"sha": "tagobject", "type": "tag"}}`)
	})
	testmux.HandleFunc("/repos/my/testrepo/git/tags/tagobject", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"object": {"sha": "abc123", "type": "commit"}}`)
	})
	testmux.HandleFunc("/repos/my/testrepo/releases/tags/v1.0.0", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{}`)
	})
	assert.NoError(t, github.CreateTag("v1.0.0", "abc123"))
	assert.Error(t, github.CreateTag("v1.0.0", "def456"))
	assert.NoError(t, github.CreateTag("v1.1.0", "abc123"))
	assert.Error(t, github.CreateTag("v1.1.0", "def456"))
	assert.NoError(t, github.CreateRelease("v1.0.0", "changelog"))
	assert.Equal(t, 2, posts)

	testmux.HandleFunc("/repos/my/testrepo", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"default_branch": "main"}`)
	})
	branch, err := github.MainBranch()
	assert.NoError(t, err)
	assert.Equal(t, "main", branch)
}

func TestGithubCommitMergeRequestAndRelatedCommits(t *testing.T) {
	testmux := http.NewServeMux()
	testserver := httptest.NewServer(testmux)
	defer testserver.Close()

	github := NewGithubBackend("test-token", "my/testrepo", "semanticore/release")
	github.server = testserver.URL

	testmux.HandleFunc("/repos/my/testrepo/commits/sha-no-pr/pulls", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	mr, err := github.CommitMergeRequest("sha-no-pr")
	assert.NoError(t, err)
	assert.Nil(t, mr)

	testmux.HandleFunc("/repos/my/testrepo/commits/sha-with-pr/pulls", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[{
			"number": 42,
			"state": "closed",
			"head": {"ref": "hotfix/payment"},
			"labels": [{"name": "change::emergency"}, {"name": "keep-me"}]
		}]`)
	})
	mr, err = github.CommitMergeRequest("sha-with-pr")
	assert.NoError(t, err)
	assert.Equal(t, &MergeRequestRef{IID: 42, SourceBranch: "hotfix/payment", Labels: []string{"change::emergency", "keep-me"}}, mr)

	testmux.HandleFunc("/repos/my/testrepo/pulls/42/commits", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[{"commit": {"message": "fix: part one"}}, {"commit": {"message": "fix: part two\n\nChange-Type: emergency"}}]`)
	})
	messages, err := github.MergeRequestCommitMessages(42)
	assert.NoError(t, err)
	assert.Equal(t, []string{"fix: part one", "fix: part two\n\nChange-Type: emergency"}, messages)
}

func TestGithubCurrentChangeLabels(t *testing.T) {
	testmux := http.NewServeMux()
	testserver := httptest.NewServer(testmux)
	defer testserver.Close()

	github := NewGithubBackend("test-token", "my/testrepo", "semanticore/release")
	github.server = testserver.URL

	testmux.HandleFunc("/repos/my/testrepo/pulls", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	labels, err := github.CurrentChangeLabels("change::")
	assert.NoError(t, err)
	assert.Nil(t, labels)
}

func TestGithubAcceptMergeRequest(t *testing.T) {
	testmux := http.NewServeMux()
	testserver := httptest.NewServer(testmux)
	defer testserver.Close()

	github := NewGithubBackend("test-token", "my/testrepo", "semanticore/release")
	github.server = testserver.URL

	noMrs := true
	testmux.HandleFunc("/repos/my/testrepo/pulls", func(w http.ResponseWriter, r *http.Request) {
		if noMrs {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		_, _ = fmt.Fprint(w, `[{"number": 5, "state": "open", "head": {"ref": "semanticore/release"}}]`)
	})
	var body map[string]string
	testmux.HandleFunc("/repos/my/testrepo/pulls/5/merge", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
	})

	assert.ErrorIs(t, github.AcceptMergeRequest("abc123"), errNoMergeRequestFound)

	noMrs = false
	assert.NoError(t, github.AcceptMergeRequest("abc123"))
	assert.Equal(t, map[string]string{"sha": "abc123", "merge_method": "squash"}, body)
}
