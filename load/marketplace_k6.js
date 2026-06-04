import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

export const errorRate = new Rate('marketplace_errors');
export const latencyP50 = new Trend('latency_p50', true);
export const latencyP95 = new Trend('latency_p95', true);
export const latencyP99 = new Trend('latency_p99', true);

const DEFAULT_STAGES = [
  { duration: '2m',  target: 500 },
  { duration: '3m',  target: 2000 },
  { duration: '5m',  target: 5000 },
  { duration: '10m', target: 10000 },
  { duration: '3m',  target: 0 },
];

export const options = {
  scenarios: {
    gateway: {
      executor: 'ramping-vus',
      stages: __ENV.K6_CUSTOM_STAGES === '1'
        ? JSON.parse(__ENV.K6_STAGES || '[]')
        : DEFAULT_STAGES,
      gracefulRampDown: '60s',
    },
  },
  thresholds: {
    marketplace_errors: ['rate<0.01'],
    http_req_duration: ['p(95)<3000', 'p(99)<5000'],
  },
};

const baseURL = (__ENV.MARKETPLACE_BASE_URL || 'http://127.0.0.1:28083').replace(/\/$/, '');
const apiKey = __ENV.MARKETPLACE_API_KEY;
const model = __ENV.MARKETPLACE_MODEL || 'qwen-test';

export default function () {
  if (!apiKey) {
    throw new Error('MARKETPLACE_API_KEY is required');
  }
  const payload = JSON.stringify({
    model,
    messages: [
      { role: 'system', content: 'You are a helpful assistant.' },
      { role: 'user', content: 'Say hello in exactly three words.' },
    ],
    max_tokens: 20,
    stream: false,
  });
  const res = http.post(`${baseURL}/v1/chat/completions`, payload, {
    headers: {
      Authorization: `Bearer ${apiKey}`,
      'Content-Type': 'application/json',
    },
    timeout: __ENV.K6_TIMEOUT || '30s',
  });

  const ok = check(res, {
    'status is 200': (r) => r.status === 200,
    'has choices': (r) => !!r.json('choices.0.message.content'),
  });
  errorRate.add(!ok);

  if (res.timings && res.timings.duration) {
    latencyP50.add(res.timings.duration);
    latencyP95.add(res.timings.duration);
    latencyP99.add(res.timings.duration);
  }

  sleep(Number(__ENV.K6_SLEEP || 0.05));
}

export function handleSummary(data) {
  const m = data.metrics;
  return {
    stdout: `
═══════════════════════════════════════════════════════
  Marketplace Load Test Summary
═══════════════════════════════════════════════════════
  VUs max:           ${m.vus_max?.values?.value || 'N/A'}
  Requests total:    ${m.http_reqs?.values?.count || 0}
  Error rate:        ${((m.marketplace_errors?.values?.rate || 0) * 100).toFixed(2)}%
  Avg duration:      ${(m.http_req_duration?.values?.avg || 0).toFixed(1)}ms
  P50:               ${(m.http_req_duration?.values?.p(50) || 0).toFixed(1)}ms
  P95:               ${(m.http_req_duration?.values?.p(95) || 0).toFixed(1)}ms
  P99:               ${(m.http_req_duration?.values?.p(99) || 0).toFixed(1)}ms
  Max:               ${(m.http_req_duration?.values?.max || 0).toFixed(1)}ms
  Throughput:        ${((m.http_reqs?.values?.rate || 0)).toFixed(1)} req/s
═══════════════════════════════════════════════════════
`,
  };
}
