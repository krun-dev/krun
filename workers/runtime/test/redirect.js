import assert from "node:assert/strict";

const url = "https://example.invalid/redirect";

export default {
  async test() {
    assert.throws(() => new Request(url, { redirect: "error" }), TypeError);
    await assert.rejects(fetch(url, { redirect: "error" }), TypeError);

    const manual = await fetch(url, { redirect: "manual" });
    assert.equal(manual.status, 302);
    assert.equal(manual.ok, false);
    assert.equal(manual.redirected, false);

    const followed = await fetch(url, { redirect: "follow" });
    assert.equal(followed.status, 200);
    assert.equal(followed.redirected, true);
    assert.equal(await followed.text(), "ok");
  },
};
