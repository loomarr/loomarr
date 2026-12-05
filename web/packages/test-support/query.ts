// The QueryClient factory on its own, for tests that run in node and so cannot load the render harness
// (it pulls in the design system and Testing Library).
export { createTestQueryClient } from "./src/render/query-client";
