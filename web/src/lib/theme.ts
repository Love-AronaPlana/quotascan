interface ThemeApi {
  cycle(): string;
  mode(): string;
  label(): string;
}

declare global {
  interface Window {
    __qsTheme?: ThemeApi;
  }
}

/** Cycles auto -> light -> dark. The script in <head> owns the state. */
export function cycleTheme(): void {
  window.__qsTheme?.cycle();
}
