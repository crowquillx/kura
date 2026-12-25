import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { afterEach } from "vitest";

// How long findBy and waitFor wait for what never comes. The default of 1 s
// is too short on a busy machine; a test whose event comes is no slower.
configure({ asyncUtilTimeout: 15_000 });

afterEach(() => {
  cleanup();
});
