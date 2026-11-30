package webscript

import (
	"context"
	"path"
	"time"

	"chat-agent/internal/webtools"
)

func (c *runner) screenshot(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	if err := c.env.Files.check(step.Path); err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	browser, ok := c.env.Source.(interface {
		BrowserEnabled() bool
		Screenshot(context.Context, string) ([]byte, string, error)
	})
	if !ok || !browser.BrowserEnabled() {
		return nil, stepFailure(index, step, failure(StageBackend, CodeBrowserUnavailable, "this host has no browser worker for screenshots"))
	}
	if c.fetches >= c.limits.MaxFetches || len(c.artifacts) >= maxArtifacts {
		return nil, stepFailure(index, step, failure(StageBudget, CodeBudgetExhausted, "the plan's fetch or artifact budget is exhausted"))
	}
	c.fetches++
	image, finalURL, err := browser.Screenshot(c.ctx, source.page.URL)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	if c.ctx.Err() != nil {
		return nil, stepFailure(index, step, classify(c.ctx.Err()))
	}
	hash, err := c.env.Files.Export(step.Path, image, "missing", webtools.ScreenshotLimit)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	now := c.env.now().UTC().Format(time.RFC3339)
	c.addSource(Source{URL: finalURL, Via: "browser-screenshot", FetchedAt: now, Step: stepName(index, step)})
	a := Artifact{Name: path.Base(step.Path), Path: step.Path, Format: "png", Bytes: len(image), SHA256: hash, Created: now}
	c.artifacts = append(c.artifacts, a)
	c.envelope.Target = TargetBrowser
	return &value{kind: kindObject, data: map[string]any{
		"artifact": a, "url": finalURL, "media_type": "image/png", "observed_at": now,
		"next": "offer the new viewport capture with workspace_share; it was captured after the original page observation",
	}}, nil
}
