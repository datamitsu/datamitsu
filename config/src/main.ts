import { mapOfApps } from "./apps";
import { DATAMITSU_AGENT_GUIDE, DATAMITSU_CONFIG_AUTHOR_GUIDE } from "./prompts/generated";
import { mapOfRuntimes } from "./runtimes";
import { reconcileTurbo } from "./turbo";

function getConfig(config: config.Config): config.Config {
  /**
   * @type config.Config
   */
  const configOutput = {
    ...config,
    apps: {
      ...config.apps,
      ...mapOfApps,
    },
    managedConfigs: {
      "turbo.json": { content: reconcileTurbo, scope: "git-root" as const },
      ...config.managedConfigs,
    },
    name: "embedded",
    runtimes: {
      ...config.runtimes,
      ...mapOfRuntimes,
    },
    sharedStorage: {
      ...config.sharedStorage,
      "datamitsu-agent-prompt": DATAMITSU_AGENT_GUIDE,
      "datamitsu-config-author-prompt": DATAMITSU_CONFIG_AUTHOR_GUIDE,
      "pnpm-workspace-defaults": YAML.stringify(pnpmWorkspaceDefaults),
    },
    version: "core",
  };

  return configOutput;
}

globalThis.getConfig = getConfig;

function getMinVersion(): string {
  return "0.0.1";
}

globalThis.getMinVersion = getMinVersion;
