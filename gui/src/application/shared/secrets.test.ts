import { describe, expect, it } from "vitest";
import { CUT } from "./clean";
import { HIDDEN, maskText, maskValue, secretName } from "./secrets";

describe("secretName", () => {
  it.each(["http.request.header.authorization", "http.request.header.cookie", "db.password", "x-api-key", "apiKey", "AWS_SECRET_ACCESS_KEY", "access_token", "card.number", "session.id", "DB_PASS", "encryption_key", "SECRET_KEY_BASE", "X-Amz-Signature", "clientSecret"])("hides %s", (name) => expect(secretName(name)).toBe(true));
  it.each(["gen_ai.usage.input_tokens", "db.query.text", "http.route", "messaging.rabbitmq.routing_key", "keyboard.layout", "code.function.name", "order.number", "token_type", "token_count", "bypass"])("shows %s", (name) => expect(secretName(name)).toBe(false));
});

describe("maskText", () => {
  it.each([
    ["connecting to postgres://shop:hunter2@postgres:5432/shop?x=1", `connecting to postgres://shop:${HIDDEN}@postgres:5432/shop?x=1`],
    ["redis://:hunter2@redis:6379", `redis://:${HIDDEN}@redis:6379`],
    ["Authorization: Bearer abcdefgh.ijkl-12", `Authorization: ${HIDDEN}`],
    ["Authorization: Token abc123def", `Authorization: ${HIDDEN}`],
    ["x-authorization: ApiKey abc123\nnext", `x-authorization: ${HIDDEN}\nnext`],
    ["curl -H 'Authorization: Token abc123' http://api/x", `curl -H 'Authorization: ${HIDDEN}' http://api/x`],
    ["sent Bearer abcdefgh", `sent Bearer ${HIDDEN}`],
    ["Cookie: a=1; sessionid=xyz987; b=2", `Cookie: ${HIDDEN}`],
    ['{"cookie":"a=1; sid=9","id":4}', `{"cookie":"${HIDDEN}","id":4}`],
    ['body "{\\"user\\":\\"ben\\",\\"password\\":\\"hunter2\\"}"', `body "{\\"user\\":\\"ben\\",\\"password\\":\\"${HIDDEN}\\"}"`],
    ['{"password": "hun\\"ter2", "id": 4}', `{"password": "${HIDDEN}", "id": 4}`],
    ["DB_PASS=hunter2 up", `DB_PASS=${HIDDEN} up`],
    ["mysqldump --user root --password hunter2 shop", `mysqldump --user root --password ${HIDDEN} shop`],
    ["login --token=abc123 --verbose", `login --token=${HIDDEN} --verbose`],
    ["CREATE ROLE shop WITH PASSWORD 'hunter2'", `CREATE ROLE shop WITH PASSWORD '${HIDDEN}'`],
    ["postgres://shop:p@ss/w0rd@db:5432/shop", `postgres://shop:${HIDDEN}@db:5432/shop`],
    ["connect mysql://root:s3cr3t@db failed", `connect mysql://root:${HIDDEN}@db failed`],
    ["GET /f?X-Amz-Signature=ab12cd&x=1", `GET /f?X-Amz-Signature=${HIDDEN}&x=1`],
    ["encryption_key=abc SECRET_KEY_BASE=def", `encryption_key=${HIDDEN} SECRET_KEY_BASE=${HIDDEN}`],
    [`using ${"npm_"}${"a1".repeat(18)}`, `using ${HIDDEN}`],
    [`post https://hooks.slack.com/${"services"}/T000/B000/abcDEF`, `post https://hooks.slack.com/${"services"}/${HIDDEN}`],
    ["otp=123456 cvv=123", `otp=${HIDDEN} cvv=${HIDDEN}`],
    ["GET /reset?token=supersecret", `GET /reset?token=${HIDDEN}`],
    ["password=hunter2 rejected by db", `password=${HIDDEN} rejected by db`],
    ["login password=hunter2 user=ben", `login password=${HIDDEN} user=ben`],
    ['{"token": "abc def", "id": 4}', `{"token": "${HIDDEN}", "id": 4}`],
    ['access_token="abc", ip="1.2.3.4"', `access_token="${HIDDEN}", ip="1.2.3.4"`],
    ["?api_key=abc123&page=2", `?api_key=${HIDDEN}&page=2`],
    ["DB_PASSWORD: s3cret", `DB_PASSWORD: ${HIDDEN}`],
    ["got eyJhbGciOiJI.eyJzdWIiOiJz.c2lnbmF0dXJl back", `got ${HIDDEN} back`],
    [`key ${"ghp_"}${"a1".repeat(18)} used`, `key ${HIDDEN} used`],
    ["paid with 4242 4242 4242 4242", `paid with ${HIDDEN}`],
    ["-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\nok", `${HIDDEN}\nok`],
  ])("hides the secret of %j", (text, shown) => expect(maskText(text)).toBe(shown));

  it.each([
    "POST /checkout 201 163ms user=1054",
    "input_tokens=512 output_tokens=90",
    "password: null",
    "token expired",
    "basic authentication failed",
    "pass: 12, fail: 3",
    "GET https://shop.test:8443/p?mail=a@b.example",
    "at 1767177750000 took 16 ms",
    "order 4242424242424241 shipped",
    "see http://localhost:3000/@vite/client",
    "SELECT amount_cents FROM prices WHERE sku = $1",
  ])("leaves %j alone", (text) => expect(maskText(text)).toBe(text));

  it("does not change a text it already masked", () => {
    const once = maskText("password=hunter2 token: 'x' https://a:b@c Authorization: Basic abcdefgh");
    expect(maskText(once)).toBe(once);
    expect(once).not.toMatch(/hunter2|abcdefgh/);
  });
  it.each<[string, (n: number) => string]>([["hex", (n) => "0123456789abcdef".repeat(n / 16)], ["base64", (n) => "eyJhbGciOiJIUzI1NiIs+/Zk".repeat(n / 24)], ["ids", (n) => `token ${"3f1a-99bc-".repeat(n / 10)}`], ["names", (n) => "a.password_".repeat(n / 11)], ["schemes", (n) => "a://b:".repeat(n / 6)], ["quotes", (n) => "password=\\\"".repeat(n / 11)]])("is quick with a long line of %s", (_, make) => {
    const text = make(CUT);
    maskText(text);
    const start = performance.now();
    maskText(text);
    expect(performance.now() - start).toBeLessThan(20);
  });
});

describe("maskValue", () => {
  it("goes by the name, then by the value", () => {
    expect(maskValue("http.request.header.cookie", "sid=1")).toBe(HIDDEN);
    expect(maskValue("url.full", "https://a:b@c/d")).toBe(`https://a:${HIDDEN}@c/d`);
    expect(maskValue("http.route", "/checkout")).toBe("/checkout");
    expect(maskValue("db.password", "")).toBe("");
  });
});
