// F-learnings Task 8: embeddable library entrypoints (build:lib) - the same
// distribution idea as OpenHands build:lib. Host applications (Super_App,
// ERP shells) embed console pieces instead of iframing the whole SPA,
// taking arch principle N1 (Headless) all the way to the UI layer.
export { EventStream } from '~/components/EventStream';
export type { SSEEvent } from '~/components/EventStream';
export { NO_NODE, isNoNode, isHealthy, selectActiveNode, persistActiveNode, readActiveNode } from '~/api/node-selection';
export { EventDedup, eventKey } from '~/lib/event-dedup';
