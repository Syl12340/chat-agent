package webscript

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"time"
)

const maxDownloadSize = 4 << 20

func (c *runner) download(index int, step Step, url string) (*value, *Failure) {
	if err := c.env.Files.check(step.Path); err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	downloader, ok := c.env.Source.(interface {
		Download(context.Context, string, int64) ([]byte, string, error)
	})
	if !ok {
		return nil, stepError(index, step, "this endpoint does not offer workspace downloads")
	}
	if c.fetches >= c.limits.MaxFetches {
		return nil, stepFailure(index, step, failure(StageBudget, CodeBudgetExhausted, "the plan's fetch budget is exhausted"))
	}
	if step.ExpectedSHA256 != "" {
		if decoded, err := hex.DecodeString(step.ExpectedSHA256); err != nil || len(decoded) != sha256.Size ||
			hex.EncodeToString(decoded) != step.ExpectedSHA256 {
			return nil, stepError(index, step, "expected_sha256 must be a lowercase SHA-256 of the source file")
		}
	}
	slots := c.env.runtime().downloadSlots
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-c.ctx.Done():
		return nil, stepFailure(index, step, classify(c.ctx.Err()))
	}
	c.fetches++
	data, mediaType, err := downloader.Download(c.ctx, url, maxDownloadSize)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	if len(data) == 0 {
		return nil, stepFailure(index, step, failure(StageWorkspace, CodeUnsupportedValue, "the source returned an empty file"))
	}
	digest := sha256.Sum256(data)
	if step.ExpectedSHA256 != "" && hex.EncodeToString(digest[:]) != step.ExpectedSHA256 {
		return nil, stepFailure(index, step, failure(StageWorkspace, CodeUnsupportedValue, "the file hash differs from the expected source hash"))
	}
	if err := c.ctx.Err(); err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	hash, err := c.env.Files.Export(step.Path, data, "missing", maxDownloadSize)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	at := c.env.now().UTC().Format(time.RFC3339)
	c.addSource(Source{URL: url, Via: "download-request", Bytes: len(data), FetchedAt: at, Step: stepName(index, step)})
	artifact := Artifact{
		Name: path.Base(step.Path), Path: step.Path, Format: "download",
		Bytes: len(data), SHA256: hash, Created: at,
	}
	c.artifacts = append(c.artifacts, artifact)
	return &value{kind: kindObject, data: map[string]any{
		"artifact": artifact, "media_type": mediaType, "requested_url": url,
		"next": "process the local file with an approved workspace tool or offer it to the user with workspace_share",
	}}, nil
}
