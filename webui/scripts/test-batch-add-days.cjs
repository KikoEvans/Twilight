const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { test } = require("node:test");
const ts = require("typescript");

const source = fs.readFileSync(path.join(__dirname, "../src/lib/batch-add-days.ts"), "utf8");
const compiled = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
}).outputText;
const moduleExports = {};
vm.runInNewContext(compiled, { exports: moduleExports });
const { summarizeBatchAddDays, batchAddDaysScopeError, BATCH_ADD_DAYS_MAX_USERS } = moduleExports;

test("mixed response uses array lengths, reads message/code and picks the neutral variant", () => {
  const summary = summarizeBatchAddDays({
    success: [1],
    failed: [{ uid: 2, code: "RENEW_REQUIRES_EMBY", message: "需先绑定 Emby 才能续期" }],
  });
  assert.equal(summary.successCount, 1);
  assert.equal(summary.failedCount, 1);
  assert.deepEqual(summary.successUids, [1]);
  assert.equal(summary.variant, "default");
  assert.equal(summary.failures.length, 1);
  assert.equal(summary.failures[0].uid, 2);
  assert.equal(summary.failures[0].code, "RENEW_REQUIRES_EMBY");
  assert.equal(summary.failures[0].message, "需先绑定 Emby 才能续期");
});

test("all-success response reports success variant and zero failures", () => {
  const summary = summarizeBatchAddDays({ success: [1, 2, 3], failed: [] });
  assert.equal(summary.successCount, 3);
  assert.equal(summary.failedCount, 0);
  assert.equal(summary.variant, "success");
});

test("all-failed response keeps every failure reason", () => {
  const summary = summarizeBatchAddDays({
    success: [],
    failed: [
      { uid: 7, code: "USER_EXPIRY_PERMANENT", message: "永久账号" },
      { uid: 8, code: "RENEW_REQUIRES_EMBY", message: "未绑定" },
    ],
  });
  assert.equal(summary.successCount, 0);
  assert.equal(summary.failedCount, 2);
  assert.equal(summary.variant, "default");
  assert.deepEqual(summary.failures.map((item) => item.uid), [7, 8]);
});

test("empty and malformed responses collapse to an empty successful summary", () => {
  for (const response of [null, undefined, {}, { success: null, failed: null }]) {
    const summary = summarizeBatchAddDays(response);
    assert.equal(summary.successCount, 0);
    assert.equal(summary.failedCount, 0);
    assert.equal(summary.variant, "success");
    // 数组由 vm 内部的 realm 创建，跨 realm 的 deepStrictEqual 会因原型不同失败，改比长度。
    assert.equal(summary.successUids.length, 0);
    assert.equal(summary.failures.length, 0);
  }
  const malformed = summarizeBatchAddDays({ success: [1, "2"], failed: [null, { uid: 3 }] });
  assert.equal(malformed.successCount, 1);
  assert.equal(malformed.failedCount, 1);
  assert.equal(malformed.failures[0].message, "");
});

test("virtual all/emby scopes are blocked; manual selection honours the 200 cap", () => {
  assert.equal(BATCH_ADD_DAYS_MAX_USERS, 200);
  assert.equal(batchAddDaysScopeError("manual", 0), "");
  assert.equal(batchAddDaysScopeError("manual", 200), "");
  assert.equal(batchAddDaysScopeError("manual", 201), "too_many");
  assert.equal(batchAddDaysScopeError("all", 1), "virtual_scope");
  assert.equal(batchAddDaysScopeError("all", 0), "virtual_scope");
  assert.equal(batchAddDaysScopeError("emby", 5), "virtual_scope");
});
