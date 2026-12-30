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

export type BuildMetadata = {
  version_count: number;
  artifact_counts?: Record<string, number>;
  version_ids?: Record<string, string[]>;
};
type BuildGroup = { builds: Build[]; deployments: DeploymentLabel[]; count: number };

// The API orders the rows and returns labels and counts for whole artifacts,
// including artifacts spanning more than one page.
export function groupBuilds(
  page: BuildMetadata & { items: Build[] },
  env: Environment,
  activating: boolean,
) {
  const groups: BuildGroup[] = [];
  const artifacts = new Map<string, BuildGroup>();
  for (const build of page.items) {
    const artifact = build.state === "succeeded" ? build.artifact_id : undefined;
    const existing = artifact && artifacts.get(artifact);
    if (existing) {
      existing.builds.push(build);
      continue;
    }
    const group: BuildGroup = { builds: [build], deployments: [], count: 1 };
    groups.push(group);
    if (!artifact) continue;
    artifacts.set(artifact, group);
    group.count = page.artifact_counts?.[artifact] ?? 1;
    if (!env.enabled) continue;
    const ids = new Set(page.version_ids?.[artifact]);
    function add(id: string | undefined, status: DeploymentLabel["status"]) {
      if (!id || !ids.delete(id)) return;
      group.deployments.push({ id, status, percentage: trafficPercentage(env, id, activating) });
    }
    add(env.version_id, activating ? "生效中" : "当前版本");
    add(env.candidate_version, "灰度版本");
    add(env.confirmed_version_id, "上次已确认");
    for (const id of ids) add(id, "历史版本");
  }
  return groups;
}
