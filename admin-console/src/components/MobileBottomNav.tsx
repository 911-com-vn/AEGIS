import { NavLink } from 'react-router-dom';

const MOBILE_ITEMS = [
  { to: '/admin/approvals', label: 'Inbox' },
  { to: '/admin/factories', label: 'Factories' },
  { to: '/admin/chat', label: 'Chat' },
  { to: '/admin/runs', label: 'Runs' },
  { to: '/admin/system', label: 'System' },
];

/**
 * Paperclip Wave 9 #17: Floating mobile bottom navigation bar (md:hidden)
 * with >=44px touch targets for supervising Overnight Factories on phones.
 */
export function MobileBottomNav() {
  return (
    <nav
      aria-label="Mobile navigation"
      data-testid="mobile-bottom-nav"
      className="md:hidden fixed bottom-3 left-3 right-3 z-40 rounded-full border border-border bg-background/90 backdrop-blur-md shadow-lg px-2 py-1 flex items-center justify-around"
    >
      {MOBILE_ITEMS.map((item) => (
        <NavLink
          key={item.to}
          to={item.to}
          aria-label={`Mobile ${item.label}`}
          className={({ isActive }) =>
            `min-h-[44px] min-w-[44px] px-2.5 rounded-full flex items-center justify-center text-xs font-medium transition-colors ${
              isActive
                ? 'bg-primary text-primary-foreground'
                : 'text-muted-foreground hover:text-foreground'
            }`
          }
        >
          {item.label}
        </NavLink>
      ))}
    </nav>
  );
}
