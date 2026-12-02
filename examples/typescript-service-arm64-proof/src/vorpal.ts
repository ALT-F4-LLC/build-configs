import {
  ConfigContext,
  OciImage,
  TypeScript,
  TypeScriptDevelopmentEnvironment,
} from "@altf4llc/vorpal-sdk";

const systems = ["aarch64-linux"];
const shellArtifact = "typescript-service-arm64-proof-shell";
const imageArtifact = "typescript-service-arm64-proof-image";

async function main(): Promise<void> {
  const context = ConfigContext.create();
  const target = context.getArtifactName();

  if (target === shellArtifact) {
    const just = await context.fetchArtifactAlias("just:1.45.0");
    await new TypeScriptDevelopmentEnvironment(shellArtifact, systems)
      .withArtifacts([just])
      .build(context);
  } else if (target === imageArtifact) {
    const service = await new TypeScript("typescript-service-arm64-proof", systems)
      .withEntrypoint("src/main.ts")
      .withIncludes(["bun.lock", "package.json", "src/main.ts", "tsconfig.json"])
      .build(context);
    const rootfs = await context.fetchArtifactAlias("linux-vorpal:latest");

    await new OciImage(imageArtifact, rootfs)
      .withAliases([`${imageArtifact}:latest`])
      .withArtifacts([service])
      .build(context);
  } else {
    throw new Error(`unknown artifact target: ${target}`);
  }

  await context.run();
}

void main();
