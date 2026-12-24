# AEGIS Admin Console — UI Primitives & Accessibility Rules

- **Primitive picker (`#108`):** `Tooltip` (icon labels), `HoverCard` (rich preview), `DropdownMenu` (click menu), `Popover` (anchored form), `Dialog` (blocking decision only), `SecuritySurface` (approve/trust/delete), `Sheet` (edge drawer), `UiBlockCard` (agent question/result card).
- **A11y tests (`#136`):** prefer `getByRole`/`getByLabelText`/`getByText` over `data-testid`; verify keyboard submit (`Enter`) and quiet dismiss (`Esc`).
- **Component fixtures (`#147`):** cover `default`, `loading`, `empty`, `error`, and `100-node` states via Vitest without a live gateway.
