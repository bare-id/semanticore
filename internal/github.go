package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
)

type Github struct {
	server string
	token  string
	repo   string
	// releaseBranch is the bot-managed head branch of the release pull request
	releaseBranch string
}

var _ Backend = Github{}

func NewGithubBackend(token, repo, releaseBranch string) Github {
	return Github{
		server:        "https://api.github.com",
		token:         token,
		repo:          repo,
		releaseBranch: releaseBranch,
	}
}

func (github Github) request(method, endpoint string, expectedStatus int, body interface{}, target interface{}) error {
	var bodyReader io.Reader = nil
	if body != nil {
		bodybytes, _ := json.Marshal(body)
		bodyReader = bytes.NewBuffer(bodybytes)
	}

	log.Printf("[Github] %s: %s", method, github.server+"/repos/"+github.repo+endpoint)
	req, err := http.NewRequest(method, github.server+"/repos/"+github.repo+endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("unable to create request: %w", err)
	}
	if body != nil {
		req.Header.Set("content-type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Authorization", "Bearer "+github.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("unable to send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != expectedStatus {
		b, _ := io.ReadAll(resp.Body)
		err := fmt.Errorf("expected status is %d: %v %s", expectedStatus, resp, string(b))
		if resp.StatusCode == http.StatusNotFound {
			return errors.Join(errNotFound, err)
		}
		return err
	}
	if target == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("unable to decode body: %w", err)
	}
	return nil
}

func (github Github) findOpenMergeRequest() (int, error) {
	var mrs []struct {
		ID    int    `json:"id"`
		IID   int    `json:"number"`
		State string `json:"state"`
		Head  struct {
			Ref string `json:"ref"`
		} `json:"head"`
	}

	if err := github.request(http.MethodGet, "/pulls", http.StatusOK, nil, &mrs); err != nil {
		return 0, fmt.Errorf("unable to get merge requests: %w", err)
	}

	for _, mr := range mrs {
		if mr.Head.Ref == github.releaseBranch && mr.State == "open" {
			log.Printf("[Github] merge request found: %d", mr.IID)
			return mr.IID, nil
		}
	}

	return 0, errNoMergeRequestFound
}

type githubPullBody struct {
	State string `json:"state,omitempty"`
	Base  string `json:"base,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Head  string `json:"head,omitempty"`
}

func (github Github) CloseMergeRequest() error {
	iid, err := github.findOpenMergeRequest()
	if errors.Is(err, errNoMergeRequestFound) {
		return nil
	}
	if err != nil {
		return err
	}

	data := githubPullBody{
		State: "closed",
	}
	return github.request(http.MethodPatch, fmt.Sprintf("/pulls/%d", iid), http.StatusOK, data, nil)
}

func (github Github) MergeRequest(target, title, description, labels string) error {
	iid, err := github.findOpenMergeRequest()
	if err != nil && !errors.Is(err, errNoMergeRequestFound) {
		return err
	}

	data := githubPullBody{
		Base:  target,
		Title: title,
		Body:  description,
	}
	if iid > 0 {
		if err := github.request(http.MethodPatch, fmt.Sprintf("/pulls/%d", iid), http.StatusOK, data, nil); err != nil {
			return err
		}
		return github.syncPullRequestChangeLabels(iid, labels)
	}
	data.Head = github.releaseBranch
	var created struct {
		IID int `json:"number"`
	}
	if err := github.request(http.MethodPost, "/pulls", http.StatusCreated, data, &created); err != nil {
		return err
	}
	return github.syncPullRequestChangeLabels(created.IID, labels)
}

func (github Github) AcceptMergeRequest(sha string) error {
	iid, err := github.findOpenMergeRequest()
	if err != nil {
		return err
	}

	// shortcut: REST has no auto-merge, so this fails while required checks are pending; upgrade to GraphQL enablePullRequestAutoMerge if needed
	data := struct {
		SHA         string `json:"sha"`
		MergeMethod string `json:"merge_method"`
	}{SHA: sha, MergeMethod: "squash"}
	return github.request(http.MethodPut, fmt.Sprintf("/pulls/%d/merge", iid), http.StatusOK, data, nil)
}

func (github Github) syncPullRequestChangeLabels(iid int, labels string) error {
	if iid < 1 {
		return nil
	}

	var existingLabels []struct {
		Name string `json:"name"`
	}
	if err := github.request(http.MethodGet, fmt.Sprintf("/issues/%d/labels", iid), http.StatusOK, nil, &existingLabels); err != nil {
		return err
	}

	existing := make([]string, 0, len(existingLabels))
	for _, label := range existingLabels {
		existing = append(existing, label.Name)
	}

	desired := parseLabels(labels)
	merged := syncChangeLabels(existing, desired, namespacedLabelPrefix(desired))
	return github.request(http.MethodPut, fmt.Sprintf("/issues/%d/labels", iid), http.StatusOK, merged, nil)
}

func (github Github) CommitMergeRequest(sha string) (*MergeRequestRef, error) {
	var prs []struct {
		Number int    `json:"number"`
		State  string `json:"state"`
		Head   struct {
			Ref string `json:"ref"`
		} `json:"head"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := github.request(http.MethodGet, fmt.Sprintf("/commits/%s/pulls", sha), http.StatusOK, nil, &prs); err != nil {
		return nil, fmt.Errorf("unable to get pull requests for commit %s: %w", sha, err)
	}
	if len(prs) == 0 {
		return nil, nil
	}

	chosen := prs[0]
	for _, pr := range prs {
		if pr.State == "closed" {
			chosen = pr
			break
		}
	}

	labels := make([]string, 0, len(chosen.Labels))
	for _, label := range chosen.Labels {
		labels = append(labels, label.Name)
	}

	return &MergeRequestRef{IID: chosen.Number, SourceBranch: chosen.Head.Ref, Labels: labels}, nil
}

func (github Github) MergeRequestCommitMessages(iid int) ([]string, error) {
	var commits []struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := github.request(http.MethodGet, fmt.Sprintf("/pulls/%d/commits", iid), http.StatusOK, nil, &commits); err != nil {
		return nil, fmt.Errorf("unable to get commits for pull request #%d: %w", iid, err)
	}
	out := make([]string, 0, len(commits))
	for _, c := range commits {
		out = append(out, c.Commit.Message)
	}
	return out, nil
}

func (github Github) CurrentChangeLabels(prefix string) ([]string, error) {
	iid, err := github.findOpenMergeRequest()
	if errors.Is(err, errNoMergeRequestFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var existingLabels []struct {
		Name string `json:"name"`
	}
	if err := github.request(http.MethodGet, fmt.Sprintf("/issues/%d/labels", iid), http.StatusOK, nil, &existingLabels); err != nil {
		return nil, err
	}

	var out []string
	for _, label := range existingLabels {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label.Name)), strings.ToLower(prefix)) {
			out = append(out, strings.TrimSpace(label.Name))
		}
	}
	return out, nil
}

func (github Github) IssuePrefixedLabels(id int, prefix string) ([]string, error) {
	var existingLabels []struct {
		Name string `json:"name"`
	}
	if err := github.request(http.MethodGet, fmt.Sprintf("/issues/%d/labels", id), http.StatusOK, nil, &existingLabels); err != nil {
		return nil, fmt.Errorf("unable to get labels for issue %d: %w", id, err)
	}
	var out []string
	for _, label := range existingLabels {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label.Name)), strings.ToLower(prefix)) {
			out = append(out, strings.TrimSpace(label.Name))
		}
	}
	return out, nil
}

type githubRefBody struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type githubObject struct {
	Object struct {
		SHA  string `json:"sha"`
		Type string `json:"type"`
	} `json:"object"`
}

func (github Github) CreateTag(tag, ref string) error {
	var existing githubObject
	err := github.request(http.MethodGet, "/git/ref/tags/"+url.PathEscape(tag), http.StatusOK, nil, &existing)
	if err == nil && existing.Object.Type == "tag" {
		// annotated tag: the ref points to a tag object, which points to the commit
		err = github.request(http.MethodGet, "/git/tags/"+existing.Object.SHA, http.StatusOK, nil, &existing)
	}
	if err == nil {
		return checkExistingTag(tag, existing.Object.SHA, ref)
	}
	if !errors.Is(err, errNotFound) {
		return fmt.Errorf("unable to look up tag %s: %w", tag, err)
	}

	data := githubRefBody{
		Ref: "refs/tags/" + tag,
		SHA: ref,
	}
	return github.request(http.MethodPost, "/git/refs", http.StatusCreated, data, nil)
}

type githubReleaseBody struct {
	TagName              string `json:"tag_name"`
	Name                 string `json:"name"`
	GenerateReleaseNotes bool   `json:"generate_release_notes"`
	Body                 string `json:"body"`
}

func (github Github) CreateRelease(tag, changelog string) error {
	err := github.request(http.MethodGet, "/releases/tags/"+url.PathEscape(tag), http.StatusOK, nil, nil)
	if err == nil {
		log.Printf("[semanticore] release %s already exists, nothing to do", tag)
		return nil
	}
	if !errors.Is(err, errNotFound) {
		return fmt.Errorf("unable to look up release %s: %w", tag, err)
	}

	data := githubReleaseBody{
		TagName:              tag,
		Name:                 tag,
		GenerateReleaseNotes: true,
		Body:                 changelog,
	}
	return github.request(http.MethodPost, "/releases", http.StatusCreated, data, nil)
}

func (github Github) MainBranch() (string, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}

	if err := github.request(http.MethodGet, "", http.StatusOK, nil, &repo); err != nil {
		return "", fmt.Errorf("unable to get repository: %w", err)
	}

	return repo.DefaultBranch, nil
}

func (github Github) SetAuth(r *http.Request) {
	r.SetBasicAuth("Github-ci-token", github.token)
}

func (github Github) Name() string {
	return "Github-auth"
}

func (github Github) String() string {
	masked := "*******"
	if github.token == "" {
		masked = "<empty>"
	}

	return fmt.Sprintf("%s - %s", github.Name(), masked)
}
