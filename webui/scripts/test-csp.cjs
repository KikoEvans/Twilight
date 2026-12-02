const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { test } = require("node:test");
const ts = require("typescript");

const source = fs.readFileSync(path.join(__dirname, "../src/lib/csp.ts"), "utf8");
const compiled = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
}).outputText;
const moduleExports = {};
vm.runInNewContext(compiled, { exports: moduleExports, URL });
const {
  buildContentSecurityPolicy,
  isHttpsRequestHeaders,
  resolveCspRequestOrigin,
} = moduleExports;

function directive(csp, name) {
  return csp.split("; ").find((part) => part.startsWith(`${name} `)) || "";
}

test("img-src is an allowlist instead of any https host", () => {
  const csp = buildContentSecurityPolicy({
    isDev: false,
    requestOrigin: "https://panel.example.com",
    apiUrl: "https://api.example.com/api",
    extraImg: "https://img-proxy.example.org/t/p * https: javascript:alert(1)",
  });
  const img = directive(csp, "img-src").split(" ");
  assert.ok(!img.includes("https:"), img.join(" "));
  assert.ok(!img.includes("*"), img.join(" "));
  for (const expected of ["'self'", "data:", "blob:", "https://api.example.com", "https://image.tmdb.org", "https://*.bgm.tv", "https://img-proxy.example.org"]) {
    assert.ok(img.includes(expected), `missing ${expected} in ${img.join(" ")}`);
  }
});

test("production script-src keeps self + unsafe-inline without eval", () => {
  const csp = buildContentSecurityPolicy({ isDev: false, isHttps: true, requestOrigin: "https://panel.example.com" });
  assert.equal(directive(csp, "script-src"), "script-src 'self' 'unsafe-inline' https://static.cloudflareinsights.com");
  assert.match(directive(csp, "connect-src"), /wss:\/\/panel\.example\.com/);
  assert.ok(csp.split("; ").includes("upgrade-insecure-requests"));
});

test("plain HTTP omits upgrade-insecure-requests while HTTPS proxy enables it", () => {
  const httpCsp = buildContentSecurityPolicy({
    isDev: false,
    isHttps: false,
    requestOrigin: "http://101.33.73.124:3000",
  });
  assert.ok(!httpCsp.split("; ").includes("upgrade-insecure-requests"), httpCsp);
  assert.match(directive(httpCsp, "connect-src"), /ws:\/\/101\.33\.73\.124:3000/);

  const proxiedHttpsCsp = buildContentSecurityPolicy({
    isDev: false,
    isHttps: true,
    requestOrigin: "http://127.0.0.1:3000",
  });
  assert.ok(proxiedHttpsCsp.split("; ").includes("upgrade-insecure-requests"), proxiedHttpsCsp);

  const httpsHeaders = new Map([
    ["x-forwarded-proto", "https, http"],
    ["x-forwarded-host", "panel.example.com"],
  ]);
  const isHttps = isHttpsRequestHeaders(httpsHeaders, "http:");
  assert.equal(isHttps, true);
  assert.equal(resolveCspRequestOrigin(httpsHeaders, "http://0.0.0.0:3000", isHttps), "https://panel.example.com");

  const httpHeaders = new Map([["host", "101.33.73.124:3000"]]);
  assert.equal(isHttpsRequestHeaders(httpHeaders, "http:"), false);
  assert.equal(resolveCspRequestOrigin(httpHeaders, "http://0.0.0.0:3000", false), "http://101.33.73.124:3000");
});
