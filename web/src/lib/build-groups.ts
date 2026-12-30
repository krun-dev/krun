import type { Build, Environment, WorkerData } from "./workers";

export type DeploymentLabel = {
  id: string;
  status: "当前版本" | "灰度版本" | "历史版本" | "生效中" | "上次已确认";
  percentage?: number;
};

// Changing just the split can leave both stable version IDs equal until the new revision is confirmed.
export function isActivating(data: WorkerData, env: Environment) {
  return (
    env.version_id !== env.confirmed_version_id ||
    data.operations.some((op) => op.environment === env.name && op.state === "committed")
  );
}

export function trafficPercentage(env: Environment, id: string, activating: boolean) {
  if (!env.enabled || !env.version_id || activating) {
    return undefined;
  }
  const weight = env.candidate_version ? (env.candidate_weight ?? 0) : 0;
  if (id === env.version_id) return (100000 - weight) / 1000;
  if (id === env.candidate_version) return weight / 1000;
  return 0;
}

type BuildGroup = { builds: Build[]; deployments: DeploymentLabel[] };

// A version freezes both configuration and code. Several versions can point
// to one artifact, and publishing an existing version may not select a build.
export function groupBuilds(data: WorkerData, env: Environment) {
  const groups: BuildGroup[] = [];
  const artifacts = new Map<string, BuildGroup>();
  for (const build of data.builds) {
    const artifact = build.state === "succeeded" ? build.artifact_id : undefined;
    const existing = artifact && artifacts.get(artifact);
    if (existing) {
      existing.builds.push(build);
      continue;
    }
    const group: BuildGroup = { builds: [build], deployments: [] };
    groups.push(group);
    if (artifact) artifacts.set(artifact, group);
  }

  const activating = isActivating(data, env);
  const seen = new Set<string>();
  function add(id: string | undefined, status: DeploymentLabel["status"]) {
    if (!id || seen.has(id)) return;
    const version = data.versions[id];
    if (!version || version.environment !== env.name) return;
    const group = artifacts.get(version.artifact_id);
    if (!group) return;
    seen.add(id);
    group.deployments.push({ id, status, percentage: trafficPercentage(env, id, activating) });
  }

  if (env.enabled) {
    add(env.version_id, activating ? "生效中" : "当前版本");
    add(env.candidate_version, "灰度版本");
    add(env.confirmed_version_id, "上次已确认");
    for (const entry of data.histories[env.name] ?? []) {
      add(entry.version_id, "历史版本");
    }
  }
  return { groups, versionCount: seen.size };
}

// Paginate rows after grouping. An artifact can span pages, so repeat its
// deployment labels on each page and keep the count for the entire group.
export function buildGroupsOnPage(groups: BuildGroup[], start: number, end: number) {
  const visible = [];
  let offset = 0;
  for (const group of groups) {
    if (offset >= end) break;
    const count = group.builds.length;
    if (offset + count > start) {
      visible.push({
        deployments: group.deployments,
        count,
        builds: group.builds.slice(Math.max(0, start - offset), end - offset),
      });
    }
    offset += count;
  }
  return visible;
}
