import { useEffect, useState } from 'react';
import type { Locale } from '~/i18n/messages';

function readStoredLocale(): Locale {
  try {
    return window.localStorage.getItem('aegis:locale') === 'vi' ? 'vi' : 'en';
  } catch {
    return 'en';
  }
}

export function useLocale(): Locale {
  const [locale, setLocale] = useState<Locale>(() => readStoredLocale());

  useEffect(() => {
    const onLocale = () => setLocale(readStoredLocale());
    window.addEventListener('aegis:locale', onLocale);
    window.addEventListener('storage', onLocale);
    return () => {
      window.removeEventListener('aegis:locale', onLocale);
      window.removeEventListener('storage', onLocale);
    };
  }, []);

  return locale;
}
