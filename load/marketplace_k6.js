import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate } from 'k6/metrics';

export const errorRate = new Rate('marketplace_errors');

export const options = {
  scenarios: {
    gateway: {
      executor: 'ramping-vus',
      stages: [
        { duration: __ENV.K6_STAGE_1 || '30s', target: Number(__ENV.K6_VUS_1 || 50) },
        { duration: __ENV.K6_STAGE_2 || '1m', target: Number(__ENV.K6_VUS_2 || 200) },
        { duration: __ENV.K6_STAGE_3 || '30s', target: 0 },
      ],
      gracefulRampDown: '30s',
    },
  },
  thresholds: {
    marketplace_errors: ['rate<0.01'],
    http_req_duration: ['p(95)<2000'],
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
    messages: [{ role: 'user', content: 'load test ping' }],
    stream: false,
  });
  const res = http.post(`${baseURL}/v1/chat/completions`, payload, {
    headers: { Authorization: `Bearer ${apiKey}`, 'Content-Type': 'application/json' },
    timeout: __ENV.K6_TIMEOUT || '30s',
  });
  const ok = check(res, {
    'status is 200': (r) => r.status === 200,
    'has choices': (r) => !!r.json('choices.0.message.content'),
  });
  errorRate.add(!ok);
  sleep(Number(__ENV.K6_SLEEP || 0.1));
}
