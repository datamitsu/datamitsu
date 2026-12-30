/**
 * What the current route selects out of a snapshot: one answer, read by every view and every number
 * on screen. Search text, project type and the runtime filter combine here and nowhere else — a
 * view that filtered for itself would disagree with the counter beside it the first time someone
 * touched a filter.
 */

import {
  type AppDefinition,
  isToolMatching,
  type Manifest,
  type Route,
  runtimeNames,
  type Tool,
} from "./model.ts";

export interface RuntimeFamily {
  count: number;
  label: string;
  runtime: string;
}

export interface Selection {
  /**
   * The apps the filters leave: lit in the orbit, listed in the directory.
   */
  apps: AppDefinition[];
  /**
   * Every runtime family the snapshot has, counted under the search and project filters but not
   * under the runtime filter itself — the strip keeps its shape, and a reader can see what
   * following another runtime would give.
   */
  families: RuntimeFamily[];
  managedConfigs: Manifest["managedConfigs"];
  projectTypes: Manifest["projectTypes"];
  tools: Tool[];
  /**
   * What the snapshot holds in total, for the "N of M" a filtered view shows.
   */
  totals: { apps: number; managedConfigs: number; projectTypes: number; tools: number };
}

interface OperationNode {
  id: string;
  kind: string;
  name: string;
  prerequisites: string[];
  skipped: boolean;
}

export function matchingApps(data: Manifest, route: Route): AppDefinition[] {
  const tools = matchingTools(data, { ...route, q: "" });
  return searchApps(data, route.q).filter(
    (app) =>
      (!route.runtime || app.runtime === route.runtime) &&
      (!route.project || tools.some((tool) => tool.operations.some((op) => op.app === app.name))),
  );
}

export function matchingTools(data: Manifest, route: Route): Tool[] {
  const graph = route.view === "operations" && route.list === "graph";
  const current = graph && route.graphScope === "current" ? data.currentProjectTypes : undefined;
  const toolRoute = graph ? { ...route, project: "" } : route;
  // A tool is named by its own id as well as by the apps it runs, so a search
  // that lights an app in the orbit keeps the tool that drives it in the table.
  // Without that, "lint" would select ruff the app and drop ruff the tool.
  const searched = new Set(searchApps(data, route.q).map((app) => app.name));
  return data.tools.filter(
    (tool) =>
      (!current?.length ||
        !tool.projectTypes.length ||
        tool.projectTypes.some((type) => current.includes(type))) &&
      (isToolMatching(tool, toolRoute) ||
        (isToolMatching(tool, { ...toolRoute, q: "" }) &&
          tool.operations.some((op) => searched.has(op.app)))) &&
      (!route.runtime ||
        tool.operations.some((op) =>
          data.apps.some((app) => app.name === op.app && app.runtime === route.runtime),
        )),
  );
}

export function operationGraph(tools: Tool[], operation: string) {
  const byID = new Map<string, OperationNode>();
  for (const tool of tools) {
    for (const op of tool.operations) {
      if (operation !== "all" && operation !== op.kind) continue;
      const id = `${op.kind}:${tool.id}`;
      byID.set(id, {
        id,
        kind: op.kind,
        name: tool.id,
        prerequisites: (op.dependsOn ?? []).map((name) => `${op.kind}:${name}`),
        skipped: tool.skipped,
      });
    }
  }
  const nodes = [...byID.values()];
  const linked = new Set<OperationNode>();
  const dependencies: { prerequisites: OperationNode[]; target: OperationNode }[] = [];
  for (const target of nodes) {
    const prerequisites: OperationNode[] = [];
    for (const id of target.prerequisites) {
      const source = byID.get(id);
      if (!source) continue;
      prerequisites.push(source);
      linked.add(source);
    }
    if (prerequisites.length) {
      linked.add(target);
      dependencies.push({ prerequisites, target });
    }
  }
  const neighbors = new Map<OperationNode, OperationNode[]>();
  const add = (from: OperationNode, to: OperationNode) => {
    const list = neighbors.get(from);
    if (list) list.push(to);
    else neighbors.set(from, [to]);
  };
  const incoming = new Map(
    dependencies.map(({ prerequisites, target }) => [target, prerequisites]),
  );
  for (const { prerequisites, target } of dependencies) {
    for (const source of prerequisites) {
      add(source, target);
      add(target, source);
    }
  }
  const unseen = new Set(linked);
  const components: { columns: OperationNode[][]; edges: typeof dependencies }[] = [];
  for (const root of linked) {
    if (!unseen.delete(root)) continue;
    const members = [root];
    let cursor = 0;
    while (cursor < members.length) {
      const node = members[cursor]!;
      cursor += 1;
      for (const neighbor of neighbors.get(node) ?? []) {
        if (unseen.delete(neighbor)) members.push(neighbor);
      }
    }
    const columns: OperationNode[][] = [];
    const ranks = new Map<OperationNode, number>();
    const rank = (node: OperationNode): number => {
      const known = ranks.get(node);
      if (known !== undefined) return known;
      ranks.set(node, 0);
      const level = Math.max(0, ...(incoming.get(node) ?? []).map((parent) => rank(parent) + 1));
      ranks.set(node, level);
      return level;
    };
    for (const node of members) {
      const level = rank(node);
      const column = columns[level] ?? [];
      column.push(node);
      columns[level] = column;
    }
    const rows = new Map<OperationNode, number>();
    for (const col of columns) {
      if (!col) continue;
      const center = (node: OperationNode) => {
        const parents = incoming.get(node) ?? [];
        return (
          parents.reduce((sum, parent) => sum + (rows.get(parent) ?? 0), 0) / (parents.length || 1)
        );
      };
      col.sort((a, b) => center(a) - center(b) || a.name.localeCompare(b.name));
      col.forEach((node, row) => rows.set(node, row));
    }
    const edges: typeof dependencies = [];
    for (const target of members) {
      const prerequisites = incoming.get(target);
      if (prerequisites) edges.push({ prerequisites, target });
    }
    components.push({ columns, edges });
  }
  return { components, dependencies, isolated: nodes.filter((node) => !linked.has(node)), nodes };
}

/**
 * The runtime families present in what the route selects, in the order the snapshot lists them. The
 * embed's runtime distribution and its text fallback read this.
 */
export function runtimeCounts(data: Manifest, route: Route): RuntimeFamily[] {
  const apps = matchingApps(data, route);
  return [...new Set(apps.map((app) => app.runtime))].map((runtime) => ({
    count: apps.filter((app) => app.runtime === runtime).length,
    label: runtimeNames[runtime] ?? runtime,
    runtime,
  }));
}

export function select(data: Manifest, route: Route): Selection {
  const apps = matchingApps(data, route);
  const tools = matchingTools(data, route);
  const selectedTools = new Set(tools.map((tool) => tool.id));
  const withoutRuntime = matchingApps(data, { ...route, runtime: "" });
  return {
    apps,
    families: [...new Set(data.apps.map((app) => app.runtime))].map((runtime) => ({
      count: withoutRuntime.filter((app) => app.runtime === runtime).length,
      label: runtimeNames[runtime] ?? runtime,
      runtime,
    })),
    // A file with no declared tool belongs to the configuration itself, not to a
    // selection of it, so only a project filter can take it out of view.
    managedConfigs: data.managedConfigs.filter(
      (file) =>
        (!route.project ||
          file.projectTypes.length === 0 ||
          file.projectTypes.includes(route.project)) &&
        (file.tools.length === 0 || file.tools.some((id) => selectedTools.has(id))),
    ),
    projectTypes: route.project
      ? data.projectTypes.filter((project) => project.id === route.project)
      : data.projectTypes,
    tools,
    totals: {
      apps: data.apps.length,
      managedConfigs: data.managedConfigs.length,
      projectTypes: data.projectTypes.length,
      tools: data.tools.length,
    },
  };
}

/**
 * The apps a search text names. Text is the one filter both kinds share, so it is applied in one
 * place and read by the app and the tool matcher alike.
 */
function searchApps(data: Manifest, q: string): AppDefinition[] {
  const needle = q.toLowerCase().trim();
  return data.apps.filter((app) =>
    `${app.name} ${app.description} ${app.runtime}`.toLowerCase().includes(needle),
  );
}
