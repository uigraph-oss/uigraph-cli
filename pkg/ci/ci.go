// Package ci reads what a CI system says about the job it is running.
package ci

import (
	"encoding/json"
	"os"
	"strings"
)

// Run is where test results come from. Every field may be empty.
type Run struct {
	// ID is the same for everything one job does, and differs between jobs and between attempts
	// at the same job. On GitHub all jobs of one matrix share it: nothing GitHub sets by default
	// tells them apart.
	ID     string
	URL    string
	Commit string
	// Branch is the source branch for a pull request. Tag is set instead when a tag was built.
	Branch string
	Tag    string
}

// Detect reads GitHub Actions' and GitLab CI's variables. Those come before git, which has a
// detached HEAD in CI and so knows no branch, and on a GitHub pull request sits on a merge commit
// that is in nobody's history.
func Detect() Run {
	switch {
	case os.Getenv("GITHUB_ACTIONS") == "true":
		return github()
	case os.Getenv("GITLAB_CI") != "":
		return gitlab()
	}
	return Run{}
}

func github() Run {
	run := Run{Commit: os.Getenv("GITHUB_SHA")}
	id, attempt := os.Getenv("GITHUB_RUN_ID"), os.Getenv("GITHUB_RUN_ATTEMPT")
	if id != "" {
		run.ID = strings.Join([]string{"github", id, attempt, os.Getenv("GITHUB_JOB")}, ":")
		if server, repo := os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY"); server != "" && repo != "" {
			run.URL = server + "/" + repo + "/actions/runs/" + id
			if attempt != "" {
				run.URL += "/attempts/" + attempt
			}
		}
	}
	switch {
	case os.Getenv("GITHUB_HEAD_REF") != "":
		run.Branch = os.Getenv("GITHUB_HEAD_REF")
	case os.Getenv("GITHUB_REF_TYPE") == "tag":
		run.Tag = os.Getenv("GITHUB_REF_NAME")
	default:
		run.Branch = os.Getenv("GITHUB_REF_NAME")
	}
	if head := pullRequestHead(os.Getenv("GITHUB_EVENT_PATH")); head != "" {
		run.Commit = head
	}
	return run
}

// pullRequestHead is the commit that was pushed, from the event GitHub saves next to the job.
func pullRequestHead(eventPath string) string {
	raw, err := os.ReadFile(eventPath)
	if err != nil {
		return ""
	}
	var event struct {
		PullRequest struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return ""
	}
	return event.PullRequest.Head.SHA
}

func gitlab() Run {
	run := Run{
		URL:    os.Getenv("CI_JOB_URL"),
		Commit: os.Getenv("CI_COMMIT_SHA"),
		Tag:    os.Getenv("CI_COMMIT_TAG"),
	}
	// A retry and each job of a matrix get a job id of their own.
	if id := os.Getenv("CI_JOB_ID"); id != "" {
		run.ID = "gitlab:" + id
	}
	if run.Tag == "" {
		run.Branch = os.Getenv("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME")
		if run.Branch == "" {
			run.Branch = os.Getenv("CI_COMMIT_REF_NAME")
		}
	}
	return run
}
