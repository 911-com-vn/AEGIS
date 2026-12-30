import { configure } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';

// Under parallel Vitest load in verify containers, async React Query hydration
// and lazy tab mounts can exceed Testing Library's default 1000ms timeout.
configure({ asyncUtilTimeout: 5000 });
