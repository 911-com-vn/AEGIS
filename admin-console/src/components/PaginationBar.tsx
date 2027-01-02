import { Button } from '~/components/ui/button';
import { Select } from '~/components/ui/select';

export interface PaginationBarProps {
  total: number;
  page: number;
  pageSize: number;
  onPageChange: (page: number) => void;
  onPageSizeChange: (pageSize: number) => void;
  locale: 'vi' | 'en';
  pageSizeOptions?: number[];
  ariaLabel?: string;
}

export function PaginationBar({
  total,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
  locale,
  pageSizeOptions = [10, 20, 50],
  ariaLabel,
}: PaginationBarProps) {
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const showingFrom = total === 0 ? 0 : pageStart + 1;
  const showingTo = Math.min(pageStart + pageSize, total);

  return (
    <nav
      aria-label={ariaLabel ?? (locale === 'vi' ? 'Phân trang' : 'Pagination')}
      className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card px-4 py-2.5 text-xs"
    >
      <div className="flex flex-wrap items-center gap-3 text-muted-foreground tabular-nums">
        <span>
          {locale === 'vi'
            ? `Hiển thị ${showingFrom}–${showingTo} / ${total}`
            : `Showing ${showingFrom}–${showingTo} of ${total}`}
        </span>
        <label className="inline-flex items-center gap-1.5">
          <span>{locale === 'vi' ? 'Mỗi trang' : 'Per page'}</span>
          <Select
            aria-label={locale === 'vi' ? 'Số mục mỗi trang' : 'Items per page'}
            value={pageSize}
            onChange={(e) => onPageSizeChange(Number(e.target.value))}
            className="h-7 w-auto px-2 py-0 text-xs"
          >
            {pageSizeOptions.map((opt) => (
              <option key={opt} value={opt}>
                {opt}
              </option>
            ))}
          </Select>
        </label>
      </div>
      <div className="flex items-center gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-7 px-2.5 text-xs"
          disabled={safePage <= 1}
          onClick={() => onPageChange(Math.max(1, safePage - 1))}
        >
          {locale === 'vi' ? 'Trước' : 'Previous'}
        </Button>
        <span className="text-muted-foreground tabular-nums whitespace-nowrap">
          {locale === 'vi'
            ? `Trang ${safePage} / ${totalPages}`
            : `Page ${safePage} / ${totalPages}`}
        </span>
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="h-7 px-2.5 text-xs"
          disabled={safePage >= totalPages}
          onClick={() => onPageChange(Math.min(totalPages, safePage + 1))}
        >
          {locale === 'vi' ? 'Sau' : 'Next'}
        </Button>
      </div>
    </nav>
  );
}
