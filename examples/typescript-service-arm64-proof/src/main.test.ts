import { expect, test } from "bun:test";

import { message } from "./main";

test("proof service message", () => {
  expect(message).toBe("typescript-service arm64 proof");
});
