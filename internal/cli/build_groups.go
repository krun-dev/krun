package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/krun-dev/krun/internal/domain"
)

type buildGroup struct {
	Artifact string   `json:"artifact_id,omitempty"`
	Builds   []string `json:"build_ids"`
	Versions []string `json:"version_ids"`
}

func (c *Client) buildGroups(ctx context.Context, args []string) error {
	f := flags("build groups", c.Err)
	target := c.workerFlags(f)
	name := environmentFlag(f)
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	if err := requireID(*name, "env"); err != nil {
		return err
	}
	// Use one overview so a deployment cannot change between list and status requests.
	var overview struct {
		Operations   []domain.WorkerOperation        `json:"operations"`
		Builds       []domain.WorkerBuild            `json:"builds"`
		Versions     map[string]domain.WorkerVersion `json:"versions"`
		Environments []struct {
			Environment domain.WorkerEnvironment `json:"environment"`
			History     []domain.WorkerHistory   `json:"history"`
		} `json:"environments"`
	}
	if err := c.request(ctx, "GET", base+"/overview", nil, &overview, false); err != nil {
		return err
	}
	for _, entry := range overview.Environments {
		env := entry.Environment
		if env.Name != *name {
			continue
		}
		result := map[string]any{
			"environment":          env.Name,
			"enabled":              env.Enabled,
			"version_id":           env.Version,
			"confirmed_version_id": env.Confirmed,
			"items":                groupBuilds(overview.Builds, overview.Versions, env, entry.History),
		}
		activating := env.Version != env.Confirmed || slices.ContainsFunc(overview.Operations, func(op domain.WorkerOperation) bool {
			return op.Environment == env.Name && op.State == "committed"
		})
		result["activating"] = activating
		if env.Enabled && !activating {
			result["traffic"] = releasePercentages(env.Version, env.WorkerGradualRelease)
		}
		if env.Candidate != "" {
			result["candidate_version"] = env.Candidate
		}
		if len(entry.History) > 0 {
			result["last_confirmed_at"] = entry.History[0].Time
		}
		return c.outputJSON(result)
	}
	return fmt.Errorf("environment %q is unavailable", *name)
}

func groupBuilds(builds []domain.WorkerBuild, versions map[string]domain.WorkerVersion, env domain.WorkerEnvironment, history []domain.WorkerHistory) []*buildGroup {
	groups := make([]*buildGroup, 0)
	byArtifact := make(map[string]*buildGroup)
	for _, build := range builds {
		artifact := ""
		if build.State == "succeeded" {
			artifact = build.Artifact
		}
		group := byArtifact[artifact]
		if group == nil {
			group = &buildGroup{Artifact: artifact, Versions: []string{}}
			groups = append(groups, group)
			if artifact != "" {
				byArtifact[artifact] = group
			}
		}
		group.Builds = append(group.Builds, build.ID)
	}
	if !env.Enabled {
		return groups
	}
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		version := versions[id]
		group := byArtifact[version.Artifact]
		if group != nil && version.Environment == env.Name {
			group.Versions = append(group.Versions, id)
			seen[id] = true
		}
	}
	add(env.Version)
	add(env.Candidate)
	add(env.Confirmed)
	for _, record := range history {
		add(record.Version)
	}
	return groups
}
