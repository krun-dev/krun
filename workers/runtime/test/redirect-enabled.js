import assert from "node:assert/strict";

export default {
  async test() {
    const ok = new Request("https://example.invalid/ok", { redirect: "error" });
    assert.equal((await fetch(ok)).status, 200);
    await assert.rejects(
      fetch("https://example.invalid/redirect", { redirect: "error" }),
      TypeError,
    );
  },
};
