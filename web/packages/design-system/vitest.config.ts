import { fileURLToPath } from "node:url";

import { withNativeProject } from "../../vitest.universal.config.js";

const config = withNativeProject();

// The on-device workshop's preview (`web/.rnstorybook`) sits outside every package and imports this
// one by name, which Metro resolves for the apps; the tests that render it need the same.
const workshop = {
  find: /^@loomarr\/design-system$/,
  replacement: fileURLToPath(new URL("./index.ts", import.meta.url)),
};

export default {
  test: {
    projects: config.test.projects.map((project) => ({
      ...project,
      resolve: { ...project.resolve, alias: [...project.resolve.alias, workshop] },
    })),
  },
};
