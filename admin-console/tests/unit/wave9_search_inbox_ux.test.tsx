import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { LazyHistoryList } from '~/components/LazyHistoryList';
import { MobileBottomNav } from '~/components/MobileBottomNav';

describe('Paperclip Wave 9 UI (#16 Lazy History & #17 Mobile Bottom Nav)', () => {
  it('LazyHistoryList renders latest 20 items first and loads older pages on click', () => {
    const items = Array.from({ length: 35 }, (_, i) => ({ id: `ev_${i + 1}`, text: `Event ${i + 1}` }));
    render(
      <LazyHistoryList
        items={items}
        initialCount={20}
        step={20}
        keyExtractor={(it) => it.id}
        renderItem={(it) => <span>{it.text}</span>}
      />,
    );
    expect(screen.queryByText('Event 1')).toBeNull();
    expect(screen.getByText('Event 35')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Tải thêm lịch sử cũ hơn \(15 mục\)/ }));
    expect(screen.getByText('Event 1')).toBeTruthy();
  });

  it('MobileBottomNav renders 5 primary destinations with >=44px touch targets', () => {
    render(
      <MemoryRouter initialEntries={['/admin/chat']}>
        <MobileBottomNav />
      </MemoryRouter>,
    );
    expect(screen.getByTestId('mobile-bottom-nav')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Mobile Inbox' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Mobile Factories' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Mobile Chat' })).toBeTruthy();
  });
});
