const PROXY_URL = 'http://127.0.0.1:18080/proxy';

export function selectInterceptor(engine) {
  switch (engine) {
    case 'claude':
      return { strategy: 'hook', env: {}, can_inject: true, can_block: false };
    case 'codex':
    case 'qodercli':
    case 'opencode':
    case 'agy':
      return {
        strategy: 'proxy', flavor: 'openai',
        env: { OPENAI_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    case 'anthropic-apikey':
      return {
        strategy: 'proxy', flavor: 'anthropic',
        env: { ANTHROPIC_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    default:
      return { strategy: 'wrapper', env: {}, can_inject: false, can_block: false };
  }
}
