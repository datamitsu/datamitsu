<script lang="ts">
  import { onDestroy } from "svelte";
  import { SvelteSet } from "svelte/reactivity";

  import type { Tool } from "./model";

  import { operationGraph } from "./selection";

  let {
    operation,
    selectTool,
    tools,
  }: { operation: string; selectTool: (name: string) => void; tools: Tool[] } = $props();
  const graph = $derived(operationGraph(tools, operation));
  let hovered = $state("");
  let focused = $state("");
  let hoverRelease: ReturnType<typeof setTimeout> | undefined;
  function highlight(id: string) {
    clearTimeout(hoverRelease);
    hovered = id;
  }
  function releaseHighlight() {
    clearTimeout(hoverRelease);
    hoverRelease = setTimeout(() => (hovered = ""), 110);
  }
  onDestroy(() => clearTimeout(hoverRelease));
  const visibleIDs = $derived(new SvelteSet(graph.nodes.map((node) => node.id)));
  const active = $derived(
    visibleIDs.has(hovered) ? hovered : visibleIDs.has(focused) ? focused : "",
  );
  $effect(() => {
    if (hovered && !visibleIDs.has(hovered)) hovered = "";
    if (focused && !visibleIDs.has(focused)) focused = "";
  });
  const related = $derived.by(() => {
    const ids = new SvelteSet([active]);
    if (active) {
      for (const { prerequisites, target } of graph.dependencies) {
        for (const source of prerequisites) {
          if (source.id === active || target.id === active) {
            ids.add(source.id);
            ids.add(target.id);
          }
        }
      }
    }
    return ids;
  });
  const step = 272;
  const pitch = 48;
  const nodeWidth = 216;
  const diagrams = $derived(
    graph.components
      .map(({ columns, edges }) => {
        const positions = new Map(
          columns.flatMap((column, x) =>
            column.map((node, y) => [node, { x: 8 + x * step, y: 8 + y * pitch }] as const),
          ),
        );
        const baseHeight = Math.max(...columns.map((column) => column.length)) * pitch + 8;
        const paths = edges.flatMap(({ prerequisites, target }) =>
          prerequisites.flatMap((source) => {
            const a = positions.get(source);
            const b = positions.get(target);
            if (!a || !b) return [];
            const x = a.x + nodeWidth;
            const y = a.y + 16;
            const end = b.y + 16;
            const mid = (x + b.x) / 2;
            return [
              {
                d: `M${x} ${y} C${mid} ${y},${mid} ${end},${b.x} ${end}`,
                from: source.id,
                to: target.id,
              },
            ];
          }),
        );
        return {
          height: baseHeight,
          nodes: [...positions].map(([node, pos]) => ({ node, ...pos })),
          paths,
          width: columns.length * step - step + nodeWidth + 16,
        };
      })
      .sort((a, b) => b.width - a.width),
  );
</script>

{#if graph.nodes.length === 0}
  <p>No matching operations.</p>
{:else}
  {#if diagrams.length}
    <p class="muted">An arrow points from a prerequisite to the operation that waits for it.</p>
    <div class="diagrams" aria-label="Connected dependency groups">
      {#each diagrams as diagram, i (i)}
        <div class={["diagram-cell", { wide: diagram.width > step + nodeWidth + 16 }]}>
          <div class="diagram" style:width={`${diagram.width + 2}px`}>
            <svg
              role="group"
              aria-label={`${diagram.nodes[0]?.node.kind ?? ""} dependency group`}
              viewBox={`0 0 ${diagram.width} ${diagram.height}`}
              width={diagram.width}
              height={diagram.height}
            >
              <defs>
                <marker
                  id={`dependency-arrow-${i}`}
                  viewBox="0 0 8 8"
                  refX="8"
                  refY="4"
                  markerWidth="7"
                  markerHeight="7"
                  orient="auto"
                >
                  <path d="M0 0L8 4L0 8Z" fill="var(--accent-base)" />
                </marker>
              </defs>
              {#each diagram.paths as path (path)}
                <path
                  class={{ dimmed: active !== "" && path.from !== active && path.to !== active }}
                  d={path.d}
                  fill="none"
                  stroke="var(--accent-base)"
                  marker-end={`url(#dependency-arrow-${i})`}
                />
              {/each}
              {#each diagram.nodes as { node, x, y } (node.id)}
                <g
                  role="button"
                  tabindex="0"
                  aria-label={`${node.name} · ${node.kind}${node.skipped ? " · skipped" : ""}`}
                  class={["graph-node", { dimmed: active !== "" && !related.has(node.id) }]}
                  transform={`translate(${x} ${y})`}
                  onpointerenter={() => highlight(node.id)}
                  onpointerleave={releaseHighlight}
                  onfocus={() => (focused = node.id)}
                  onblur={() => (focused = "")}
                  onclick={() => selectTool(node.name)}
                  onkeydown={(event) => {
                    if (event.key === "Enter" || event.key === " ") {
                      event.preventDefault();
                      selectTool(node.name);
                    }
                  }}
                >
                  <title>{node.name} · {node.kind}{node.skipped ? " · skipped" : ""}</title>
                  <rect
                    width={nodeWidth}
                    height="32"
                    rx="5"
                    fill="var(--surface-panel)"
                    stroke="var(--line-base)"
                    stroke-dasharray={node.skipped ? "3 2" : undefined}
                  />
                  <text x="9" y="21">
                    {node.name.length > 23 ? `${node.name.slice(0, 22)}…` : node.name}
                  </text>
                </g>
              {/each}
            </svg>
          </div>
        </div>
      {/each}
    </div>
  {/if}
  <details class="dependency-text" open={!diagrams.length}>
    <summary>Dependencies as text</summary>
    {#each ["fix", "lint"] as kind (kind)}
      {const dependencies = $derived(
        graph.dependencies.filter(({ target }) => target.kind === kind),
      )}
      {#if dependencies.length}
        <section class="kind" aria-label={`${kind} dependencies`}>
          <h2>{kind === "fix" ? "Fix" : "Lint"}</h2>
          <ul class="chains">
            {#each dependencies as { prerequisites, target } (target.id)}
              <li class="chain">
                <div class="target">
                  <button class="tool-name" onclick={() => selectTool(target.name)}>
                    {target.name}
                  </button>{#if target.skipped}<span class="badge skipped">Skipped</span>{/if}
                </div>
                <div class="inputs">
                  <span class="muted">Depends on</span>
                  <ul>
                    {#each prerequisites as node (node.id)}
                      <li>
                        <button class="tool-name" onclick={() => selectTool(node.name)}>
                          {node.name}
                        </button>{#if node.skipped}<span class="badge skipped">Skipped</span>{/if}
                      </li>
                    {/each}
                  </ul>
                </div>
              </li>
            {/each}
          </ul>
        </section>
      {/if}
    {/each}
  </details>
  {#if !graph.dependencies.length}<p>No dependencies match these filters.</p>{/if}
  {#if graph.isolated.length}
    <section aria-label="Operations with no visible links">
      <h2 class="independent-heading">
        Operations with no visible links ({graph.isolated.length})
      </h2>
      <div class="chips">
        {#each graph.isolated as node (node.id)}
          <button
            class={["badge", { dimmed: active !== "" && active !== node.id }]}
            onpointerenter={() => highlight(node.id)}
            onpointerleave={releaseHighlight}
            onfocus={() => (focused = node.id)}
            onblur={() => (focused = "")}
            onclick={() => selectTool(node.name)}
          >
            {node.name} · {node.kind}{node.skipped ? " · skipped" : ""}
          </button>
        {/each}
      </div>
    </section>
  {/if}
{/if}

<style>
  .diagrams {
    display: flex;
    flex-wrap: wrap;
    gap: 0.8rem;
    margin-block: 0.8rem;
    align-items: start;
  }

  .diagram-cell {
    min-width: 0;
    max-width: 100%;
  }

  .diagram-cell.wide {
    flex-basis: 100%;
  }

  .diagram {
    max-width: 100%;
    overflow-x: auto;
    border: 1px solid var(--line-base);
    border-radius: 0.5rem;
    background: var(--surface-base);
  }

  .diagram svg {
    display: block;
    max-width: none;
  }

  .diagram text {
    fill: currentcolor;
    font: 14px monospace;
  }

  .kind {
    margin-block: 1.25rem;
  }

  .kind h2 {
    margin-block: 0 0.6rem;
    font-size: 1rem;
  }

  .chains,
  .inputs ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .chains {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr));
    gap: 0.65rem;
  }

  .chain {
    border: 1px solid var(--line-base);
    background: var(--surface-panel);
    border-radius: 0.5rem;
    padding: 0.8rem;
    overflow-wrap: anywhere;
  }

  .target,
  .inputs li {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.4rem;
  }

  .target {
    padding-bottom: 0.55rem;
    border-bottom: 1px solid var(--line-base);
  }

  .inputs {
    margin-top: 0.5rem;
    font-size: 0.875rem;
  }

  .inputs ul {
    margin-top: 0.3rem;
    padding-inline-start: 0.75rem;
    border-inline-start: 2px solid var(--accent-base);
  }

  .inputs li + li {
    margin-top: 0.25rem;
  }

  .graph-node {
    cursor: pointer;
  }

  @media (prefers-reduced-motion: no-preference) {
    .graph-node,
    .diagrams path[marker-end],
    .chips button {
      transition: opacity 160ms ease-out;
    }
  }

  .dimmed {
    opacity: 0.35;
    filter: grayscale(1);
  }

  .independent-heading {
    font-size: 1rem;
    margin-block: 1rem 0.55rem;
  }

  .chips button {
    font-size: 0.875rem;
    padding: 0.26rem 0.48rem;
  }
</style>
