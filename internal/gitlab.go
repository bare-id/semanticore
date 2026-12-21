package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Gitlab struct {
	server string
	token  string
	repo   string
	// releaseBranch is the bot-managed source branch of the release merge request
	releaseBranch string
}

var _ Backend = Gitlab{}

func NewGitlabBackend(token, server, repo, releaseBranch string) Gitlab {
	return Gitlab{
		server:        "https://" + server,
		token:         token,
		repo:          repo,
		releaseBranch: releaseBranch,
	}
}

func (gitlab Gitlab) request(method, endpoint string, expectedStatus int, body io.Reader, target interface{}) error {
	log.Printf("[gitlab] %s: %s", method, gitlab.server+"/api/v4/"+endpoint)
	req, err := http.NewRequest(method, gitlab.server+"/api/v4/"+endpoint, body)
	if err != nil {
		return fmt.Errorf("unable to create request: %w", err)
	}
	if body != nil {
		req.Header.Set("content-type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("PRIVATE-TOKEN", gitlab.token)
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

var errNoMergeRequestFound = errors.New("no merge request found")

const mrCreateAttempts = 5

var mrCreateRetryDelay = 2 * time.Second

func (gitlab Gitlab) findOpenMergeRequest() (int, []string, error) {
	var mrs []struct {
		ID           int      `json:"id"`
		IID          int      `json:"iid"`
		SourceBranch string   `json:"source_branch"`
		State        string   `json:"state"`
		Labels       []string `json:"labels"`
	}

	if err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/merge_requests?state=opened&source_branch=%s", url.PathEscape(gitlab.repo), url.QueryEscape(gitlab.releaseBranch)), http.StatusOK, nil, &mrs); err != nil {
		return 0, nil, fmt.Errorf("unable to get merge requests: %w", err)
	}

	for _, mr := range mrs {
		if mr.SourceBranch == gitlab.releaseBranch && mr.State == "opened" {
			log.Printf("[gitlab] merge request found: %d", mr.IID)
			return mr.IID, mr.Labels, nil
		}
	}

	return 0, nil, errNoMergeRequestFound
}

func (gitlab Gitlab) CloseMergeRequest() error {
	iid, _, err := gitlab.findOpenMergeRequest()
	if errors.Is(err, errNoMergeRequestFound) {
		return nil
	}
	if err != nil {
		return err
	}

	data := make(url.Values)
	data.Set("state_event", "close")
	return gitlab.request(http.MethodPut, fmt.Sprintf("projects/%s/merge_requests/%d", url.PathEscape(gitlab.repo), iid), http.StatusOK, strings.NewReader(data.Encode()), nil)
}

func (gitlab Gitlab) MergeRequest(target, title, description, labels string) error {
	iid, existingLabels, err := gitlab.findOpenMergeRequest()
	if err != nil && !errors.Is(err, errNoMergeRequestFound) {
		return err
	}

	data := make(url.Values)
	data.Set("source_branch", gitlab.releaseBranch)
	data.Set("target_branch", target)
	data.Set("title", title)
	data.Set("description", description)
	data.Set("squash", "true")
	data.Set("remove_source_branch", "true")
	if iid > 0 {
		desired := parseLabels(labels)
		labels = strings.Join(syncChangeLabels(existingLabels, desired, namespacedLabelPrefix(desired)), ",")
	}
	data.Set("labels", labels)

	if iid > 0 {
		return gitlab.request(http.MethodPut, fmt.Sprintf("projects/%s/merge_requests/%d", url.PathEscape(gitlab.repo), iid), http.StatusOK, strings.NewReader(data.Encode()), nil)
	}
	for attempt := 1; ; attempt++ {
		err = gitlab.request(http.MethodPost, fmt.Sprintf("projects/%s/merge_requests", url.PathEscape(gitlab.repo)), http.StatusCreated, strings.NewReader(data.Encode()), nil)
		// GitLab refreshes its branch cache asynchronously after a push, so the just-pushed branch can be briefly unknown
		if err == nil || attempt == mrCreateAttempts || !strings.Contains(err.Error(), "does not exist") {
			return err
		}
		delay := time.Duration(attempt) * mrCreateRetryDelay
		log.Printf("[gitlab] source branch not visible yet, retrying in %s", delay)
		time.Sleep(delay)
	}
}

func (gitlab Gitlab) CreateTag(tag, ref string) error {
	var existing struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/repository/tags/%s", url.PathEscape(gitlab.repo), url.PathEscape(tag)), http.StatusOK, nil, &existing)
	if err == nil {
		return checkExistingTag(tag, existing.Commit.ID, ref)
	}
	if !errors.Is(err, errNotFound) {
		return fmt.Errorf("unable to look up tag %s: %w", tag, err)
	}

	data := make(url.Values)
	data.Set("tag_name", tag)
	data.Set("ref", ref)
	if err := gitlab.request(http.MethodPost, fmt.Sprintf("projects/%s/repository/tags", url.PathEscape(gitlab.repo)), http.StatusCreated, strings.NewReader(data.Encode()), nil); err != nil {
		return fmt.Errorf("unable to tag release %s on %s: %w", tag, ref, err)
	}
	return nil
}

func (gitlab Gitlab) AcceptMergeRequest(sha string) error {
	iid, _, err := gitlab.findOpenMergeRequest()
	if err != nil {
		return err
	}

	data := make(url.Values)
	data.Set("sha", sha)
	data.Set("squash", "true")
	data.Set("should_remove_source_branch", "true")
	// the push just started a new MR pipeline; merge_when_pipeline_succeeds is the pre-17.11 name
	data.Set("auto_merge", "true")
	data.Set("merge_when_pipeline_succeeds", "true")
	return gitlab.request(http.MethodPut, fmt.Sprintf("projects/%s/merge_requests/%d/merge", url.PathEscape(gitlab.repo), iid), http.StatusOK, strings.NewReader(data.Encode()), nil)
}

func parseLabels(raw string) []string {
	parts := strings.Split(raw, ",")
	labels := make([]string, 0, len(parts))
	for _, part := range parts {
		label := strings.TrimSpace(part)
		if label != "" {
			labels = append(labels, label)
		}
	}
	return labels
}

// commonLabelPrefix returns the longest common prefix shared by all labels.
func commonLabelPrefix(labels []string) string {
	if len(labels) == 0 {
		return ""
	}
	prefix := labels[0]
	for _, label := range labels[1:] {
		for !strings.HasPrefix(label, prefix) {
			if len(prefix) == 0 {
				return ""
			}
			prefix = prefix[:len(prefix)-1]
		}
	}
	return prefix
}

// namespacedLabelPrefix returns the common namespace prefix (up to and including "::")
// of all labels that contain "::". Returns "" when no namespaced labels are present.
func namespacedLabelPrefix(labels []string) string {
	var ns []string
	for _, l := range labels {
		if strings.Contains(l, "::") {
			ns = append(ns, l)
		}
	}
	prefix := commonLabelPrefix(ns)
	// truncate to the last "::" boundary so "change::major" → "change::"
	if idx := strings.LastIndex(prefix, "::"); idx >= 0 {
		return prefix[:idx+2]
	}
	return ""
}

func syncChangeLabels(existing, desired []string, prefix string) []string {
	final := make([]string, 0, len(existing)+len(desired))
	seen := map[string]struct{}{}

	for _, label := range existing {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label)), strings.ToLower(prefix)) {
			continue
		}
		normalized := strings.TrimSpace(label)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		final = append(final, normalized)
	}

	for _, label := range desired {
		normalized := strings.TrimSpace(label)
		if !strings.HasPrefix(strings.ToLower(normalized), strings.ToLower(prefix)) {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		final = append(final, normalized)
	}

	return final
}

func (gitlab Gitlab) CommitMergeRequest(sha string) (*MergeRequestRef, error) {
	var mrs []struct {
		IID          int      `json:"iid"`
		SourceBranch string   `json:"source_branch"`
		State        string   `json:"state"`
		Labels       []string `json:"labels"`
	}
	if err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/repository/commits/%s/merge_requests", url.PathEscape(gitlab.repo), url.PathEscape(sha)), http.StatusOK, nil, &mrs); err != nil {
		return nil, fmt.Errorf("unable to get merge requests for commit %s: %w", sha, err)
	}
	if len(mrs) == 0 {
		return nil, nil
	}

	chosen := mrs[0]
	for _, mr := range mrs {
		if mr.State == "merged" {
			chosen = mr
			break
		}
	}

	return &MergeRequestRef{IID: chosen.IID, SourceBranch: chosen.SourceBranch, Labels: chosen.Labels}, nil
}

func (gitlab Gitlab) MergeRequestCommitMessages(iid int) ([]string, error) {
	var commits []struct {
		Message string `json:"message"`
	}
	if err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/merge_requests/%d/commits", url.PathEscape(gitlab.repo), iid), http.StatusOK, nil, &commits); err != nil {
		return nil, fmt.Errorf("unable to get commits for merge request !%d: %w", iid, err)
	}
	out := make([]string, 0, len(commits))
	for _, c := range commits {
		out = append(out, c.Message)
	}
	return out, nil
}

func (gitlab Gitlab) CurrentChangeLabels(prefix string) ([]string, error) {
	_, labels, err := gitlab.findOpenMergeRequest()
	if errors.Is(err, errNoMergeRequestFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var out []string
	for _, label := range labels {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label)), strings.ToLower(prefix)) {
			out = append(out, strings.TrimSpace(label))
		}
	}
	return out, nil
}

func (gitlab Gitlab) IssuePrefixedLabels(id int, prefix string) ([]string, error) {
	var issue struct {
		Labels []string `json:"labels"`
	}
	if err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/issues/%d", url.PathEscape(gitlab.repo), id), http.StatusOK, nil, &issue); err != nil {
		return nil, fmt.Errorf("unable to get issue %d: %w", id, err)
	}
	var out []string
	for _, label := range issue.Labels {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(label)), strings.ToLower(prefix)) {
			out = append(out, strings.TrimSpace(label))
		}
	}
	return out, nil
}

func (gitlab Gitlab) CreateRelease(tag, changelog string) error {
	err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s/releases/%s", url.PathEscape(gitlab.repo), url.PathEscape(tag)), http.StatusOK, nil, nil)
	if err == nil {
		log.Printf("[semanticore] release %s already exists, nothing to do", tag)
		return nil
	}
	if !errors.Is(err, errNotFound) {
		return fmt.Errorf("unable to look up release %s: %w", tag, err)
	}

	data := make(url.Values)
	data.Set("tag_name", tag)
	data.Set("description", changelog)
	return gitlab.request(http.MethodPost, fmt.Sprintf("projects/%s/releases", url.PathEscape(gitlab.repo)), http.StatusCreated, strings.NewReader(data.Encode()), nil)
}

func (gitlab Gitlab) MainBranch() (string, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}

	if err := gitlab.request(http.MethodGet, fmt.Sprintf("projects/%s", url.PathEscape(gitlab.repo)), http.StatusOK, nil, &repo); err != nil {
		return "", fmt.Errorf("unable to get repository: %w", err)
	}

	return repo.DefaultBranch, nil
}

func (gitlab Gitlab) SetAuth(r *http.Request) {
	r.SetBasicAuth("gitlab-ci-token", gitlab.token)
}

func (gitlab Gitlab) Name() string {
	return "gitlab-auth"
}

func (gitlab Gitlab) String() string {
	masked := "*******"
	if gitlab.token == "" {
		masked = "<empty>"
	}

	return fmt.Sprintf("%s - %s", gitlab.Name(), masked)
}
