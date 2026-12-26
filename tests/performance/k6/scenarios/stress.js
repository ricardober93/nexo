import {
  configureResponseCallback,
  mintToken,
  runPaymentFlow,
} from "../lib/flow.ts";

const baseUrl = __ENV.API_URL || "http://127.0.0.1:28080";
const thinkTime = Number(__ENV.THINK_TIME || "0.05");
const defaultStages = [
  { duration: "30s", target: 5 },
  { duration: "30s", target: 15 },
  { duration: "30s", target: 30 },
  { duration: "20s", target: 0 },
];
const stages = __ENV.STRESS_STAGES ? JSON.parse(__ENV.STRESS_STAGES) : defaultStages;

configureResponseCallback();

// Stress intentionally drives the system past its capacity, so degradation is
// recorded (degradation_vus, error rate, latency) instead of failing the run on
// thresholds. Financial invariants are verified after the run by bench.sh.
export const options = {
  stages,
};

export function setup() {
  return { token: mintToken(baseUrl, "k6-stress") };
}

export default function (data) {
  runPaymentFlow(baseUrl, data.token, "stress", thinkTime);
}
