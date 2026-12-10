package workers

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/krun-dev/krun/internal/adapters/buildlog"
	"github.com/krun-dev/krun/internal/adapters/objectstore"
	"github.com/krun-dev/krun/internal/artifact"
	"github.com/krun-dev/krun/internal/domain"
)

// Each snapshot is immutable. A stale lease owner can upload an orphan but
// cannot replace the snapshot referenced by the current build owner.
func (w *Controller) SaveBuildLog(ctx context.Context, id, owner, text string) (string, error) {
	text = artifact.SafeWorkerLog(text)
	key := "build-logs/" + id + "/" + artifact.BytesDigest([]byte(owner)) + "/" + artifact.BytesDigest([]byte(text)) + ".txt"
	if err := w.EnsureBucket(ctx); err != nil {
		return "", err
	}
	err := w.PutBytes(ctx, key, []byte(text), objectstore.PutObjectOptions{ContentType: "text/plain; charset=utf-8", CacheControl: "private, no-store"})
	return key, err
}

func (w *Controller) publishBuildLog(ctx context.Context, b domain.WorkerBuild, readOutput func() string) error {
	w.localMu.Lock()
	if w.logPublished == nil {
		w.logPublished = map[string]time.Time{}
	}
	at := time.Now()
	for id, last := range w.logPublished {
		if at.Sub(last) >= 10*time.Second {
			delete(w.logPublished, id)
		}
	}
	if _, exists := w.logPublished[b.ID]; exists {
		w.localMu.Unlock()
		return nil
	}
	w.logPublished[b.ID] = at
	w.localMu.Unlock()
	key, err := w.SaveBuildLog(ctx, b.ID, w.Replica, repositoryBuildLog(b)+readOutput())
	if err != nil {
		return err
	}
	return w.Service.Store.SetClaimedBuildLogKey(ctx, b.ID, w.Replica, key)
}

func (w *Controller) FinishBuildArtifact(ctx context.Context, b domain.WorkerBuild, owner string, a domain.WorkerArtifact, text string) error {
	key, err := w.SaveBuildLog(ctx, b.ID, owner, text)
	if err != nil {
		return err
	}
	return w.Service.Store.FinishClaimedBuildWithArtifact(ctx, b.ID, owner, "succeeded", "", a, key)
}

func (w *Controller) BuildLogURL(ctx context.Context, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	client := w.S3LogRead
	if client == nil {
		client = w.S3
	}
	u, err := client.PresignedGetObject(ctx, w.Config.ArtifactStorage.Bucket, key, 5*time.Minute, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (w *Controller) ReadBuildLog(ctx context.Context, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	obj, err := w.S3.GetObject(ctx, w.Config.ArtifactStorage.Bucket, key, objectstore.GetObjectOptions{})
	if err != nil {
		return "", err
	}
	defer obj.Close()

	raw, err := io.ReadAll(io.LimitReader(obj, 32769))
	if err != nil {
		return "", err
	}
	if len(raw) > 32768 {
		return "", errors.New("build log exceeds size limit")
	}
	return string(raw), nil
}

func splitBuildLog(text string, at time.Time) []buildlog.Line {
	if text == "" {
		return nil
	}
	messages := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	lines := make([]buildlog.Line, 0, len(messages))
	for _, message := range messages {
		lines = append(lines, buildlog.Line{Message: message, Timestamp: at})
	}
	return lines
}

func formatBuildLog(lines []buildlog.Line) string {
	var text strings.Builder
	for _, line := range lines {
		text.WriteString(line.Message)
		text.WriteByte('\n')
	}
	result := text.String()
	const maxBytes = 32768
	if len(result) > maxBytes {
		result = result[len(result)-maxBytes:]
		for len(result) > 0 && !utf8.RuneStart(result[0]) {
			result = result[1:]
		}
	}
	return artifact.SafeWorkerLog(result)
}

func (w *Controller) buildOutput(ctx context.Context, b domain.WorkerBuild) string {
	if !buildlog.Pushed(b.Job) {
		return w.Kube.BuildLog(ctx, b.Job)
	}
	lines, _ := w.pushedBuildLog(ctx, b)
	return formatBuildLog(lines)
}

func (w *Controller) pushedBuildLog(ctx context.Context, b domain.WorkerBuild) ([]buildlog.Line, error) {
	if w.Config.BuilderLogs == nil {
		return nil, errors.New("build log query is not configured")
	}
	return buildlog.Read(ctx, w.Config.BuilderLogs.QueryURL, w.Config.BuilderLogs.SigningKey, b)
}

func (s *Service) readWorkerBuildLogLines(ctx context.Context, in WorkerBuildLogRead) ([]buildlog.Line, error) {
	if in.Expired {
		return nil, nil
	}
	var queryErr error
	if buildlog.Pushed(in.Build.Job) {
		lines, err := s.Controller.pushedBuildLog(ctx, in.Build)
		queryErr = err
		if len(lines) > 0 || err == nil && in.Key == "" {
			return append(splitBuildLog(repositoryBuildLog(in.Build), in.Build.Created), lines...), nil
		}
	}
	if queryErr != nil && in.Key == "" {
		return nil, domain.Unavailable("LOG_UNAVAILABLE", "Log storage unavailable")
	}
	text, err := s.Controller.ReadBuildLog(ctx, in.Key)
	if err != nil {
		return nil, domain.Unavailable("LOG_UNAVAILABLE", "Log storage unavailable")
	}
	return splitBuildLog(text, in.Build.Created), nil
}

// ReadWorkerBuildLogPage paginates the Builder's original output outside the state transaction.
func (s *Service) ReadWorkerBuildLogPage(ctx context.Context, in WorkerBuildLogRead, cursor string, limit int) ([]buildlog.Line, string, error) {
	if in.Expired {
		return nil, "", nil
	}
	active := in.Build.State != "succeeded" && in.Build.State != "failed"
	if !buildlog.Pushed(in.Build.Job) {
		offset := 0
		if cursor != "" {
			var err error
			offset, err = strconv.Atoi(cursor)
			if err != nil || offset < 0 {
				return nil, "", domain.Invalid("CURSOR_INVALID", "Invalid build log cursor")
			}
		}
		lines, err := s.readWorkerBuildLogLines(ctx, in)
		if err != nil {
			return nil, "", err
		}
		start := min(offset, len(lines))
		end := min(start+limit, len(lines))
		next := ""
		if end < len(lines) || active {
			next = strconv.Itoa(end)
		}
		return lines[start:end], next, nil
	}

	var after *buildlog.Position
	if cursor != "" {
		position, err := buildlog.ParsePosition(cursor)
		if err != nil {
			return nil, "", domain.Invalid("CURSOR_INVALID", "Invalid build log cursor")
		}
		after = &position
	}
	if s.Controller.Config.BuilderLogs == nil {
		return nil, "", domain.Unavailable("LOG_UNAVAILABLE", "Log storage unavailable")
	}
	lines, err := buildlog.ReadPage(ctx, s.Controller.Config.BuilderLogs.QueryURL, s.Controller.Config.BuilderLogs.SigningKey, in.Build, after, limit+1)
	if err != nil {
		return nil, "", domain.Unavailable("LOG_UNAVAILABLE", "Log storage unavailable")
	}
	next := ""
	if len(lines) > limit || active {
		lines = lines[:min(len(lines), limit)]
		next = cursor
		if len(lines) > 0 {
			next = lines[len(lines)-1].Cursor()
		}
	}
	if len(lines) == 0 && after == nil && in.Build.Error != "" {
		lines = splitBuildLog(artifact.SafeWorkerLog(in.Build.Error), in.Build.Created)
	}
	return lines, next, nil
}
