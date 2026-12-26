import {
  configureResponseCallback,
  mintToken,
  runPaymentFlow,
} from "../lib/flow.ts";

const baseUrl = __ENV.API_URL || "http://127.0.0.1:28080";
const minutes = Number(__ENV.MINUTES || "60");
const thinkTime = Number(__ENV.THINK_TIME || "1");

configureResponseCallback();

export const options = {
  vus: Number(__ENV.VUS || "1"),
  duration: `${minutes}m`,
  thresholds: {
    http_req_failed: ["rate<0.05"],
    http_req_duration: ["p(95)<2000", "p(99)<5000"],
    checks: ["rate>0.95"],
  },
};

export function setup() {
  return { token: mintToken(baseUrl, "k6-sustained") };
}

export default function (data) {
  runPaymentFlow(baseUrl, data.token, "sustained", thinkTime);
}
