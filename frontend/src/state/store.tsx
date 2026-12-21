/* eslint-disable react-refresh/only-export-components */
/**
 * Application store: a single React context that owns backend data, navigation
 * history, selection, overlays and every user-facing action. Components stay
 * presentational and call these actions.
 */
import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react';
import {
  ApiError,
  api,
  fileKey,
  parentPath,
  unifiedPath,
  type Account,
  type AddAccountRequest,
  type CacheStats,
  type CreateMountRequest,
  type MountConfig,
  type MountMode,
  type MountRecord,
  type PlatformInfo,
  type ProviderSpec,
  type RecentItem,
  type RemoteFile,
  type ResolvedTheme,
  type Settings,
  type Skin,
  type SortKey,
  type ThemeMode,
  type ToastTone,
  type TransferRecord,
  type TransferSummary,
  type UploadFileMeta,
  type ViewMode,
  type ViewName,
} from '../api';
import { formatBytes, pluralize } from '../lib/format';
import {
  platformFromUserAgent,
  readQueryOverrides,
  readUiPrefs,
  showDevTools,
  syncQueryParams,
  writeUiPrefs,
} from '../lib/platform';

/* ------------------------------------------------------------------ */
/* Types                                                               */
/* ------------------------------------------------------------------ */

export interface NavLocation {
  view: ViewName;
  accountId: string | null;
  path: string;
}

export interface Toast {
  id: number;
  tone: ToastTone;
  title: string;
  detail?: string;
}

export type ModalState =
  | { type: 'addCloud' }
  | { type: 'mount'; scope?: string; mode?: MountMode; configId?: string }
  | { type: 'mountConfirm'; config: MountConfig }
  | { type: 'unmountMount'; mount: MountRecord }
  | { type: 'deleteMountConfig'; config: MountConfig }
  | { type: 'mountInfo'; mount?: MountRecord; config?: MountConfig }
  | { type: 'newFolder' }
  | { type: 'rename'; file: RemoteFile }
  | { type: 'delete'; files: RemoteFile[] }
  | { type: 'uninstall' }
  | { type: 'lightbox'; file: RemoteFile }
  | null;

export interface ContextMenuState {
  x: number;
  y: number;
  file: RemoteFile;
}

export type InspectorTab = 'details' | 'activity' | 'transfers';
export type SortDir = 'asc' | 'desc';

const VIEWS: ViewName[] = ['files', 'favorites', 'recent', 'mounts', 'transfers', 'settings'];
const ROOT: NavLocation = { view: 'files', accountId: null, path: '/' };
const MIN_NAV_DELAY = 230;

const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? 'Something went wrong.');
}

async function writeClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* fall through to execCommand */
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-1000px';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}

/* ------------------------------------------------------------------ */
/* Context                                                             */
/* ------------------------------------------------------------------ */

export interface AppContextValue {
  /* platform & appearance */
  booted: boolean;
  skin: Skin;
  themeMode: ThemeMode;
  resolvedTheme: ResolvedTheme;
  transparencyOn: boolean;
  devTools: boolean;
  platformInfo: PlatformInfo | null;

  /* backend data */
  settings: Settings | null;
  providers: ProviderSpec[];
  accounts: Account[];
  mounts: MountRecord[];
  mountConfigs: MountConfig[];
  stats: CacheStats | null;
  favorites: RemoteFile[];
  recent: RecentItem[];
  transfers: TransferRecord[];
  transferSummary: TransferSummary | null;

  /* navigation */
  loc: NavLocation;
  canBack: boolean;
  canForward: boolean;
  loading: boolean;
  files: RemoteFile[];
  currentFolder: RemoteFile | null;
  pool: RemoteFile[];
  orderedFiles: RemoteFile[];
  folderLockedBy: RemoteFile | null;
  currentAccount: Account | null;

  /* search */
  searchQuery: string;
  searchActive: boolean;
  searching: boolean;
  searchResults: RemoteFile[];
  searchInputRef: RefObject<HTMLInputElement>;

  /* view preferences */
  viewMode: ViewMode;
  sortKey: SortKey;
  sortDir: SortDir;
  sidebarCollapsed: boolean;
  toggleSidebar(): void;

  /* selection & inspector */
  selectedKeys: string[];
  selectMode: boolean;
  exitingKeys: string[];
  selectedFiles: RemoteFile[];
  primaryFile: RemoteFile | null;
  inspectorOpen: boolean;
  inspectorTab: InspectorTab;

  /* overlays */
  toasts: Toast[];
  modal: ModalState;
  paletteOpen: boolean;
  contextMenu: ContextMenuState | null;

  /* appearance actions */
  previewSkin(skin: Skin): void;
  setTheme(mode: ThemeMode): Promise<void>;
  toggleTheme(): Promise<void>;
  toggleTransparency(): Promise<void>;
  setSetting(patch: Partial<Settings>): Promise<void>;

  /* navigation actions */
  navigate(target: NavLocation, opts?: { replace?: boolean; selectKey?: string | null }): void;
  goBack(): void;
  goForward(): void;
  goToAccount(accountId: string): void;
  setViewMode(mode: ViewMode): void;
  setSort(key: SortKey): void;
  focusSearch(): void;

  /* search actions */
  changeSearch(value: string): void;
  clearSearch(): void;

  /* selection & overlays */
  selectFile(file: RemoteFile, opts?: { toggle?: boolean }): void;
  setSelectMode(mode: boolean): void;
  toggleSelectMode(): void;
  clearSelection(): void;
  openContextMenu(file: RemoteFile, x: number, y: number): void;
  closeContextMenu(): void;
  openModal(modal: ModalState): void;
  closeModal(): void;
  modalExiting: boolean;
  setPaletteOpen(open: boolean): void;
  toggleInspector(): void;
  setInspectorOpen(open: boolean): void;
  setInspectorTab(tab: InspectorTab): void;
  openTransfersPanel(): void;
  dismissToast(id: number): void;
  pushToast(tone: ToastTone, title: string, detail?: string): void;
  toastError(err: unknown, title?: string): void;

  /* file actions */
  openItem(file: RemoteFile): void;
  revealFile(file: RemoteFile): void;
  openExternally(file: RemoteFile, mode: 'open' | 'edit', app?: string): Promise<void>;
  previewFile(file: RemoteFile): void;
  openLightbox(file: RemoteFile): void;
  toggleFavorite(file: RemoteFile): Promise<void>;
  toggleFavoriteSelection(): Promise<void>;
  togglePin(file: RemoteFile): Promise<void>;
  togglePinSelection(): Promise<void>;
  downloadFile(file: RemoteFile): Promise<void>;
  downloadSelection(): Promise<void>;
  copyPathSelection(): Promise<void>;
  copyText(text: string, label: string): Promise<void>;
  uploadToCurrent(files: UploadFileMeta[]): Promise<void>;
  uploading: boolean;

  /* modal-driven mutations (throw on failure so dialogs can show errors) */
  addCloud(req: AddAccountRequest): Promise<Account>;
  createMount(req: CreateMountRequest): Promise<MountRecord>;
  createFolderInCurrent(name: string): Promise<RemoteFile>;
  renameFile(file: RemoteFile, newName: string): Promise<RemoteFile>;
  deleteFiles(files: RemoteFile[]): Promise<void>;
  suggestMount(req: CreateMountRequest): Promise<import('../api').MountSuggestion>;

  /* mounts & maintenance */
  mountAll(): Promise<void>;
  unmountMount(id: string): Promise<void>;
  startMountConfig(id: string): Promise<void>;
  deleteMountConfig(id: string): Promise<void>;
  updateMountConfig(id: string, req: { mode: MountMode; location?: string }): Promise<void>;
  clearRecent(): Promise<void>;
  clearTransferHistory(): Promise<void>;
  pauseTransfer(id: string): Promise<void>;
  resumeTransfer(id: string): Promise<void>;
  cancelTransfer(id: string): Promise<void>;
  retryTransfer(id: string, restart: boolean): Promise<void>;
  clearCache(kind: 'thumbnails' | 'content' | 'all'): Promise<void>;
  removeLocalData(): Promise<void>;
}

const AppContext = createContext<AppContextValue | null>(null);

export function useApp(): AppContextValue {
  const ctx = useContext(AppContext);
  if (!ctx) throw new Error('useApp must be used inside <AppProvider>');
  return ctx;
}

/* ------------------------------------------------------------------ */
/* Provider                                                            */
/* ------------------------------------------------------------------ */

interface ListingBundle {
  listing?: { entries: RemoteFile[]; folder: RemoteFile | null };
  favorites?: RemoteFile[];
  recent?: RecentItem[];
}

export function AppProvider({ children }: { children: ReactNode }) {
  /* ---------------- appearance state ---------------- */
  const bootQuery = useMemo(() => readQueryOverrides(), []);
  const bootPrefs = useMemo(() => readUiPrefs(), []);
  const [skin, setSkin] = useState<Skin>(
    () => bootQuery.platform ?? bootPrefs.platform ?? platformFromUserAgent(),
  );
  const [themeMode, setThemeModeState] = useState<ThemeMode>(
    () => bootQuery.theme ?? bootPrefs.theme ?? 'system',
  );
  // Icon-only sidebar; open by default, choice persisted with the other UI prefs.
  const [sidebarCollapsed, setSidebarCollapsed] = useState(
    () => bootPrefs.sidebarCollapsed ?? false,
  );
  const [systemDark, setSystemDark] = useState<boolean>(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return false;
    return window.matchMedia('(prefers-color-scheme: dark)').matches;
  });
  const [devTools, setDevTools] = useState<boolean>(() => showDevTools());
  const [platformInfo, setPlatformInfo] = useState<PlatformInfo | null>(null);
  const [booted, setBooted] = useState(false);

  /* ---------------- data state ---------------- */
  const [settings, setSettings] = useState<Settings | null>(null);
  const [providers, setProviders] = useState<ProviderSpec[]>([]);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [mounts, setMounts] = useState<MountRecord[]>([]);
  const [mountConfigs, setMountConfigs] = useState<MountConfig[]>([]);
  const [stats, setStats] = useState<CacheStats | null>(null);
  const [favorites, setFavorites] = useState<RemoteFile[]>([]);
  const [recent, setRecent] = useState<RecentItem[]>([]);
  const [transfers, setTransfers] = useState<TransferRecord[]>([]);
  const [transferSummary, setTransferSummary] = useState<TransferSummary | null>(null);

  /* ---------------- navigation state ---------------- */
  const [nav, setNav] = useState<{ stack: NavLocation[]; index: number }>({
    stack: [ROOT],
    index: 0,
  });
  const loc = nav.stack[nav.index] ?? ROOT;
  const locRef = useRef<NavLocation>(loc);
  locRef.current = loc;
  const [loading, setLoading] = useState(false);
  const navTokenRef = useRef(0);
  const [files, setFiles] = useState<RemoteFile[]>([]);
  const [currentFolder, setCurrentFolder] = useState<RemoteFile | null>(null);

  /* ---------------- search state ---------------- */
  const [searchQuery, setSearchQuery] = useState('');
  const [searchActive, setSearchActive] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchResults, setSearchResults] = useState<RemoteFile[]>([]);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const searchTokenRef = useRef(0);
  const searchRef = useRef({ query: '', active: false });
  searchRef.current = { query: searchQuery, active: searchActive };

  /* ---------------- view prefs ---------------- */
  const [viewMode, setViewMode] = useState<ViewMode>('grid');
  const [sortKey, setSortKey] = useState<SortKey>('name');
  const [sortDir, setSortDir] = useState<SortDir>('asc');

  /* ---------------- selection & overlays ---------------- */
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  // Explicit multi-select mode (toolbar "Select" button): while on, item
  // clicks toggle instead of replacing the selection, and items show
  // checkboxes. Leaving the mode clears the selection.
  const [selectMode, setSelectModeState] = useState(false);
  // Keys currently playing their delete-collapse animation (see
  // deleteFiles); FileCard/FileListRow fold themselves while listed.
  const [exitingKeys, setExitingKeys] = useState<string[]>([]);
  const [inspectorOpen, setInspectorOpen] = useState<boolean>(
    () => typeof window !== 'undefined' && window.innerWidth >= 1100,
  );
  const [inspectorTab, setInspectorTab] = useState<InspectorTab>('details');
  const [toasts, setToasts] = useState<Toast[]>([]);
  const toastSeq = useRef(0);
  const [modal, setModal] = useState<ModalState>(null);
  const [modalExiting, setModalExiting] = useState(false);
  const modalCloseTimer = useRef<number | null>(null);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const [uploading, setUploading] = useState(false);

  /* ---------------------------------------------------------------- */
  /* Appearance helpers                                               */
  /* ---------------------------------------------------------------- */

  const resolvedTheme: ResolvedTheme =
    themeMode === 'system' ? (systemDark ? 'dark' : 'light') : themeMode;
  const transparencyOn = settings ? !settings.reduceTransparency : (bootQuery.transparency ?? bootPrefs.transparency ?? true);

  useEffect(() => {
    if (!window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = (e: MediaQueryListEvent) => setSystemDark(e.matches);
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, []);

  // Reflect appearance on <html> (CSS variables key off these data attributes)
  // and remember it so the inline script in index.html can paint without flash.
  useEffect(() => {
    const root = document.documentElement;
    root.setAttribute('data-platform', skin);
    root.setAttribute('data-theme', resolvedTheme);
    root.setAttribute('data-transparency', transparencyOn ? 'on' : 'off');
    writeUiPrefs({ platform: skin, theme: themeMode, transparency: transparencyOn, sidebarCollapsed });
  }, [skin, resolvedTheme, transparencyOn, themeMode, sidebarCollapsed]);

  /* ---------------------------------------------------------------- */
  /* Toasts                                                           */
  /* ---------------------------------------------------------------- */

  const dismissToast = (id: number): void => setToasts((prev) => prev.filter((t) => t.id !== id));

  const pushToast = (tone: ToastTone, title: string, detail?: string): void => {
    toastSeq.current += 1;
    const id = toastSeq.current;
    setToasts((prev) => [...prev.slice(-3), { id, tone, title, detail }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 4600);
  };

  const toastError = (err: unknown, title?: string): void => {
    const code = err instanceof ApiError ? err.code : '';
    const tone: ToastTone = code === 'locked' ? 'lock' : 'error';
    const fallback =
      code === 'locked'
        ? 'Paused while a file is open'
        : code === 'exists'
          ? 'Already exists'
          : 'Couldn’t complete that';
    pushToast(tone, title ?? fallback, errorMessage(err));
  };

  /* ---------------------------------------------------------------- */
  /* Listing fetch / apply                                            */
  /* ---------------------------------------------------------------- */

  const fetchListing = async (target: NavLocation, minDelayMs = 0): Promise<ListingBundle> => {
    const wait = minDelayMs > 0 ? sleep(minDelayMs) : Promise.resolve();
    if (target.view === 'files' && target.accountId) {
      const [res] = await Promise.all([
        api.listDir({ accountId: target.accountId, path: target.path }),
        wait,
      ]);
      return { listing: { entries: res.entries, folder: res.folder } };
    }
    if (target.view === 'favorites') {
      const [res] = await Promise.all([api.listFavorites(), wait]);
      return { favorites: res };
    }
    if (target.view === 'recent') {
      const [res] = await Promise.all([api.listRecent(), wait]);
      return { recent: res };
    }
    await wait;
    return {};
  };

  const applyListing = (res: ListingBundle): void => {
    if (res.listing) {
      setFiles(res.listing.entries);
      setCurrentFolder(res.listing.folder);
    }
    if (res.favorites) setFavorites(res.favorites);
    if (res.recent) setRecent(res.recent);
  };

  const beginLocation = (target: NavLocation, opts: { selectKey?: string | null; replaceSel?: boolean } = {}): void => {
    const token = ++navTokenRef.current;
    locRef.current = target;
    if (opts.selectKey) {
      setSelectedKeys([opts.selectKey]);
    } else if (opts.replaceSel !== false) {
      setSelectedKeys([]);
    }
    setContextMenu(null);
    const listingView = target.view === 'files' || target.view === 'favorites' || target.view === 'recent';
    if (!listingView) {
      setLoading(false);
      return;
    }
    setLoading(true);
    (async () => {
      try {
        const res = await fetchListing(target, MIN_NAV_DELAY);
        if (token !== navTokenRef.current) return;
        applyListing(res);
        setLoading(false);
      } catch (err) {
        if (token !== navTokenRef.current) return;
        setLoading(false);
        toastError(err, 'Couldn’t open that folder');
      }
    })();
  };

  /* ---------------------------------------------------------------- */
  /* Silent full refresh (after mutations)                            */
  /* ---------------------------------------------------------------- */

  const refreshAll = async (targetOverride?: NavLocation): Promise<void> => {
    const target = targetOverride ?? locRef.current;
    const [accs, mnts, cfgs, st, favs, rec] = await Promise.all([
      api.listAccounts(),
      api.listMounts(),
      api.listMountConfigs(),
      api.getCacheStats(),
      api.listFavorites(),
      api.listRecent(),
    ]);
    setAccounts(accs);
    setMounts(mnts);
    setMountConfigs(cfgs);
    setStats(st);
    setFavorites(favs);
    setRecent(rec);

    if (target.view === 'files' && target.accountId) {
      try {
        const res = await api.listDir({ accountId: target.accountId, path: target.path });
        const cur = locRef.current;
        if (cur.view === 'files' && cur.accountId === target.accountId && cur.path === target.path) {
          setFiles(res.entries);
          setCurrentFolder(res.folder);
        }
      } catch {
        const cur = locRef.current;
        if (cur.view === 'files' && cur.accountId === target.accountId) {
          // Folder disappeared (deleted / account removed) — return to the cloud root.
          navigate({ view: 'files', accountId: target.accountId, path: '/' }, { replace: true });
        }
      }
    }

    const s = searchRef.current;
    if (s.active && s.query.trim()) {
      try {
        const res = await api.searchFiles({ query: s.query.trim() });
        const cur = searchRef.current;
        if (cur.active && cur.query === s.query) setSearchResults(res);
      } catch {
        /* keep previous results */
      }
    }
  };

  /* ---------------------------------------------------------------- */
  /* Navigation                                                       */
  /* ---------------------------------------------------------------- */

  const changeSearch = (value: string): void => {
    setSearchQuery(value);
    setSelectedKeys([]);
    setContextMenu(null);
    if (!value.trim()) {
      searchTokenRef.current += 1;
      setSearchActive(false);
      setSearchResults([]);
      setSearching(false);
    }
  };

  const clearSearch = (): void => {
    changeSearch('');
  };

  const focusSearch = (): void => {
    searchInputRef.current?.focus();
    searchInputRef.current?.select();
  };

  const normalizeTarget = (target: NavLocation): NavLocation => {
    if (target.view !== 'files') return { view: target.view, accountId: null, path: '/' };
    if (!target.accountId) return { view: 'files', accountId: null, path: '/' };
    if (!accounts.some((a) => a.id === target.accountId)) return ROOT;
    let path = target.path || '/';
    if (!path.startsWith('/')) path = `/${path}`;
    if (path.length > 1) path = path.replace(/\/+$/, '');
    return { view: 'files', accountId: target.accountId, path };
  };

  const navigate = (
    target: NavLocation,
    opts: { replace?: boolean; selectKey?: string | null } = {},
  ): void => {
    const normalized = normalizeTarget(target);
    const cur = locRef.current;
    const same =
      cur.view === normalized.view &&
      cur.accountId === normalized.accountId &&
      cur.path === normalized.path;
    setNav((prev) => {
      const base = prev.stack.slice(0, prev.index + 1);
      if (opts.replace) base[base.length - 1] = normalized;
      else if (!same) base.push(normalized);
      return { stack: base, index: base.length - 1 };
    });
    if (searchQuery) changeSearch('');
    beginLocation(normalized, { selectKey: opts.selectKey ?? null });
  };

  const goBack = (): void => {
    if (searchActive) {
      changeSearch('');
      return;
    }
    if (nav.index <= 0) return;
    const target = nav.stack[nav.index - 1];
    setNav({ stack: nav.stack, index: nav.index - 1 });
    beginLocation(target);
  };

  const goForward = (): void => {
    if (nav.index >= nav.stack.length - 1) return;
    const target = nav.stack[nav.index + 1];
    setNav({ stack: nav.stack, index: nav.index + 1 });
    beginLocation(target);
  };

  const goToAccount = (accountId: string): void => {
    navigate({ view: 'files', accountId, path: '/' });
  };

  const setSort = (key: SortKey): void => {
    if (key === sortKey) {
      setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'));
    } else {
      setSortKey(key);
      setSortDir(key === 'modified' || key === 'size' ? 'desc' : 'asc');
    }
  };

  /* ---------------------------------------------------------------- */
  /* Derived pools & selection                                        */
  /* ---------------------------------------------------------------- */

  const pool = useMemo<RemoteFile[]>(() => {
    if (searchActive) return searchResults;
    if (loc.view === 'files') return files;
    if (loc.view === 'favorites') return favorites;
    return [];
  }, [searchActive, searchResults, loc.view, files, favorites]);

  const orderedFiles = useMemo<RemoteFile[]>(() => {
    const dir = sortDir === 'asc' ? 1 : -1;
    return [...pool].sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      let cmp = 0;
      switch (sortKey) {
        case 'name':
          cmp = a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' });
          break;
        case 'size':
          cmp = (a.isDir ? 0 : a.size) - (b.isDir ? 0 : b.size);
          break;
        case 'modified':
          cmp = (a.modifiedAt ?? '').localeCompare(b.modifiedAt ?? '');
          break;
        case 'kind':
          cmp = (a.kind ?? '').localeCompare(b.kind ?? '');
          if (cmp === 0) cmp = a.name.localeCompare(b.name);
          break;
      }
      return cmp * dir;
    });
  }, [pool, sortKey, sortDir]);

  const selectedFiles = useMemo(
    () => pool.filter((f) => selectedKeys.includes(fileKey(f))),
    [pool, selectedKeys],
  );
  const primaryFile = selectedFiles.length > 0 ? selectedFiles[selectedFiles.length - 1] : null;

  // Drop selection keys whose items vanished (deleted, unfavorited, search changed).
  const poolKeySignature = useMemo(() => pool.map(fileKey).join('|'), [pool]);
  const selectedSignature = selectedKeys.join('|');
  useEffect(() => {
    if (!selectedKeys.length) return;
    const keys = new Set(poolKeySignature ? poolKeySignature.split('|') : []);
    const next = selectedKeys.filter((k) => keys.has(k));
    if (next.length !== selectedKeys.length) setSelectedKeys(next);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [poolKeySignature, selectedSignature]);

  const folderLockedBy = useMemo<RemoteFile | null>(() => {
    if (loc.view !== 'files' || !loc.accountId) return null;
    return files.find((f) => f.lock) ?? null;
  }, [files, loc.view, loc.accountId]);

  const currentAccount = useMemo(
    () => accounts.find((a) => a.id === loc.accountId) ?? null,
    [accounts, loc.accountId],
  );

  /* ---------------------------------------------------------------- */
  /* Search debounce                                                  */
  /* ---------------------------------------------------------------- */

  useEffect(() => {
    const q = searchQuery.trim();
    if (!q) return;
    setSearchActive(true);
    setSearching(true);
    const token = ++searchTokenRef.current;
    const timer = window.setTimeout(async () => {
      try {
        const res = await api.searchFiles({ query: q });
        if (token !== searchTokenRef.current) return;
        setSearchResults(res);
        setSearching(false);
      } catch {
        if (token !== searchTokenRef.current) return;
        setSearchResults([]);
        setSearching(false);
      }
    }, 200);
    return () => window.clearTimeout(timer);
  }, [searchQuery]);

  /* ---------------------------------------------------------------- */
  /* Selection & overlays                                             */
  /* ---------------------------------------------------------------- */

  const selectFile = (file: RemoteFile, opts: { toggle?: boolean } = {}): void => {
    const key = fileKey(file);
    setContextMenu(null);
    if (opts.toggle || selectMode) {
      setSelectedKeys((prev) => (prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]));
    } else {
      setSelectedKeys([key]);
    }
  };

  const setSelectMode = (mode: boolean): void => {
    setSelectModeState(mode);
    if (!mode) setSelectedKeys([]);
  };

  const toggleSelectMode = (): void => {
    if (selectMode) setSelectedKeys([]);
    setSelectModeState(!selectMode);
  };

  const clearSelection = (): void => setSelectedKeys([]);

  const openContextMenu = (file: RemoteFile, x: number, y: number): void => {
    const key = fileKey(file);
    // In select mode, right-clicking adds to the multi-selection instead
    // of collapsing it to the clicked item.
    setSelectedKeys((prev) =>
      prev.includes(key) ? prev : selectMode ? [...prev, key] : [key],
    );
    setContextMenu({ x, y, file });
  };

  const closeContextMenu = (): void => setContextMenu(null);

  const openModal = (next: ModalState): void => {
    if (modalCloseTimer.current !== null) {
      window.clearTimeout(modalCloseTimer.current);
      modalCloseTimer.current = null;
    }
    setModalExiting(false);
    setContextMenu(null);
    setModal(next);
  };
  // Animated close: keep the dialog mounted ~180ms in its exit state so
  // Modal can play modalOut; programmatic setModal(null) paths (e.g.
  // success flows) still close instantly by design.
  const closeModal = (): void => {
    if (modalCloseTimer.current !== null) return;
    setModalExiting(true);
    modalCloseTimer.current = window.setTimeout(() => {
      modalCloseTimer.current = null;
      setModal(null);
      setModalExiting(false);
    }, 190);
  };
  const setPaletteOpenSafe = (open: boolean): void => {
    setPaletteOpen(open);
    if (open) setContextMenu(null);
  };
  const toggleInspector = (): void => setInspectorOpen((v) => !v);
  const setInspectorOpenSafe = (open: boolean): void => setInspectorOpen(open);
  const openTransfersPanel = (): void => {
    setInspectorOpen(true);
    setInspectorTab('transfers');
  };

  /* ---------------------------------------------------------------- */
  /* File actions                                                     */
  /* ---------------------------------------------------------------- */

  const openItem = (file: RemoteFile): void => {
    if (file.isDir) {
      navigate({ view: 'files', accountId: file.accountId, path: file.path });
      return;
    }
    // Opening a file launches the OS default app for its type (via a
    // verified local copy). Space / Preview stays in-app.
    setSelectedKeys([fileKey(file)]);
    setContextMenu(null);
    void openExternally(file, 'open');
  };

  const previewFile = (file: RemoteFile): void => {
    if (file.isDir || selectedKeys.length > 1) return;
    setSelectedKeys([fileKey(file)]);
    setContextMenu(null);
    setModal({ type: 'lightbox', file });
    void api
      .recordRecent({ accountId: file.accountId, path: file.path, action: 'previewed' })
      .then(() => api.listRecent())
      .then(setRecent)
      .catch(() => undefined);
  };

  const revealFile = (file: RemoteFile): void => {
    const folder = file.isDir ? parentPath(file.path) : parentPath(file.path);
    navigate({ view: 'files', accountId: file.accountId, path: folder }, { selectKey: fileKey(file) });
    setInspectorOpen(true);
    setInspectorTab('details');
  };

  const copyText = async (text: string, label: string): Promise<void> => {
    const ok = await writeClipboard(text);
    if (ok) pushToast('success', `${label} copied`, text.length > 72 ? `${text.slice(0, 69)}…` : text);
    else pushToast('error', 'Couldn’t copy', 'Your browser blocked clipboard access. The value is shown in the inspector.');
  };

  const copyPathSelection = async (): Promise<void> => {
    if (!selectedFiles.length) return;
    const text = selectedFiles.map((f) => unifiedPath(f)).join('\n');
    await copyText(text, selectedFiles.length === 1 ? 'Path' : `${selectedFiles.length} paths`);
  };

  const downloadSelection = async (): Promise<void> => {
    if (!selectedFiles.length) return;
    const filesToGet = selectedFiles.filter((f) => !f.isDir);
    if (!filesToGet.length) {
      pushToast('info', 'Folders can’t be downloaded directly', 'Open the folder and select the files you need.');
      return;
    }
    try {
      const results = await Promise.all(
        filesToGet.map((f) => api.downloadFile({ accountId: f.accountId, path: f.path })),
      );
      await refreshAll();
      pushToast(
        'success',
        `Downloaded ${pluralize(results.length, 'file')}`,
        'Saved to your Downloads folder. (Demo — no bytes left the browser.)',
      );
    } catch (err) {
      toastError(err, 'Download failed');
    }
  };

  const downloadFile = async (file: RemoteFile): Promise<void> => {
    if (file.isDir) {
      pushToast('info', 'Folders can’t be downloaded directly', 'Open the folder and select the files you need.');
      return;
    }
    try {
      await api.downloadFile({ accountId: file.accountId, path: file.path });
      await refreshAll();
      pushToast(
        'success',
        'Downloaded',
        `“${file.name}” (${formatBytes(file.size)}) was saved to your Downloads folder. (Demo — no bytes left the browser.)`,
      );
    } catch (err) {
      toastError(err, 'Download failed');
    }
  };

  const toggleFavorite = async (file: RemoteFile): Promise<void> => {
    const next = !file.favorite;
    try {
      await api.setFavorite({ accountId: file.accountId, path: file.path, favorite: next });
      await refreshAll();
      pushToast(
        'success',
        next ? 'Added to favorites' : 'Removed from favorites',
        next
          ? `“${file.name}” is now in Favorites.`
          : `“${file.name}” was removed from Favorites.`,
      );
    } catch (err) {
      toastError(err);
    }
  };

  const toggleFavoriteSelection = async (): Promise<void> => {
    if (!selectedFiles.length) return;
    const target = !selectedFiles.every((f) => f.favorite);
    try {
      await Promise.all(
        selectedFiles.map((f) =>
          api.setFavorite({ accountId: f.accountId, path: f.path, favorite: target }),
        ),
      );
      await refreshAll();
      pushToast(
        'success',
        target ? 'Added to favorites' : 'Removed from favorites',
        selectedFiles.length === 1
          ? `“${selectedFiles[0].name}”`
          : `${selectedFiles.length} items`,
      );
    } catch (err) {
      toastError(err);
    }
  };

  const togglePin = async (file: RemoteFile): Promise<void> => {
    if (file.isDir) {
      pushToast('info', 'Folders stay on demand', 'Pin individual files to keep them available offline.');
      return;
    }
    const next = !file.pinned;
    try {
      await api.setPinned({ accountId: file.accountId, path: file.path, pinned: next });
      await refreshAll();
      pushToast(
        'success',
        next ? 'Pinned offline' : 'Removed from offline',
        next
          ? `“${file.name}” is kept in the local cache on this device.`
          : `“${file.name}” is on demand again and can be freed from the cache.`,
      );
    } catch (err) {
      toastError(err, next ? 'Couldn’t pin file' : 'Couldn’t remove offline copy');
    }
  };

  const togglePinSelection = async (): Promise<void> => {
    if (!selectedFiles.length) return;
    const candidates = selectedFiles.filter((f) => !f.isDir);
    if (!candidates.length) {
      pushToast('info', 'Folders stay on demand', 'Pin individual files to keep them available offline.');
      return;
    }
    const target = !candidates.every((f) => f.pinned);
    let done = 0;
    let firstError: unknown = null;
    for (const f of candidates) {
      try {
        await api.setPinned({ accountId: f.accountId, path: f.path, pinned: target });
        done += 1;
      } catch (err) {
        if (!firstError) firstError = err;
      }
    }
    await refreshAll();
    if (done === 0) {
      if (firstError) toastError(firstError, target ? 'Couldn’t pin file' : 'Couldn’t remove offline copy');
      return;
    }
    pushToast(
      'success',
      target ? 'Pinned offline' : 'Removed from offline',
      `${pluralize(done, 'file')} ${done === 1 ? 'is' : 'are'} ${
        target ? 'now kept in the local cache.' : 'on demand again.'
      }`,
    );
    if (firstError) toastError(firstError, 'Some files were skipped');
  };

  const openExternally = async (file: RemoteFile, mode: 'open' | 'edit', app?: string): Promise<void> => {
    try {
      const res = await api.openFile({ accountId: file.accountId, path: file.path, mode, app });
      await refreshAll();
      pushToast('success', res.message ?? `Opened “${file.name}”`);
    } catch (err) {
      toastError(err, mode === 'edit' ? 'Couldn’t open for editing' : 'Couldn’t open file');
    }
  };

  const openLightbox = (file: RemoteFile): void => {
    setModal({ type: 'lightbox', file });
    void api
      .recordRecent({ accountId: file.accountId, path: file.path, action: 'previewed' })
      .then(() => api.listRecent())
      .then(setRecent)
      .catch(() => undefined);
  };

  const uploadToCurrent = async (metas: UploadFileMeta[]): Promise<void> => {
    const cur = locRef.current;
    if (cur.view !== 'files' || !cur.accountId) {
      pushToast('info', 'Open a cloud to upload', 'Pick a cloud in the sidebar first — uploads land in the folder you are viewing.');
      return;
    }
    if (folderLockedBy) {
      pushToast(
        'lock',
        'Uploads are paused in this folder',
        `“${folderLockedBy.name}” is open in another app. Close it or eject the drive to add files here.`,
      );
      return;
    }
    if (!metas.length) return;
    setUploading(true);
    try {
      const created = await api.uploadFiles({
        accountId: cur.accountId,
        parentPath: cur.path,
        files: metas,
      });
      await refreshAll();
      setSelectedKeys(created.map(fileKey));
      setInspectorOpen(true);
      setInspectorTab('details');
      pushToast(
        'success',
        `Uploaded ${pluralize(created.length, 'file')}`,
        created.length === 1
          ? `“${created[0].name}” was added to this folder.`
          : `Added to the current folder in ${currentAccount?.name ?? 'the cloud'}.`,
      );
    } catch (err) {
      toastError(err, 'Upload failed');
    } finally {
      setUploading(false);
    }
  };

  /* ---------------------------------------------------------------- */
  /* Modal-driven mutations                                           */
  /* ---------------------------------------------------------------- */

  const addCloud = async (req: AddAccountRequest): Promise<Account> => {
    const acc = await api.addAccount(req);
    await refreshAll();
    setModal(null);
    navigate({ view: 'files', accountId: acc.id, path: '/' });
    pushToast('success', `${acc.name} connected`, 'It’s listed in All files and ready to mount as a drive.');
    return acc;
  };

  const createMount = async (req: CreateMountRequest): Promise<MountRecord> => {
    const rec = await api.createMount(req);
    await refreshAll();
    setModal(null);
    navigate({ view: 'mounts', accountId: null, path: '/' });
    pushToast(
      'success',
      `Mounted “${rec.scopeName}”`,
      rec.mode === 'fuse' ? `Available at ${rec.location}` : `Serving WebDAV at ${rec.location}`,
    );
    return rec;
  };

  const createFolderInCurrent = async (name: string): Promise<RemoteFile> => {
    const cur = locRef.current;
    if (cur.view !== 'files' || !cur.accountId) {
      throw new ApiError('validation', 'Open a cloud before creating a folder.');
    }
    const created = await api.createFolder({
      accountId: cur.accountId,
      parentPath: cur.path,
      name,
    });
    await refreshAll();
    setModal(null);
    setSelectedKeys([fileKey(created)]);
    setInspectorOpen(true);
    setInspectorTab('details');
    pushToast('success', 'Folder created', `“${created.name}” is ready.`);
    return created;
  };

  const renameFile = async (file: RemoteFile, newName: string): Promise<RemoteFile> => {
    const oldName = file.name;
    const updated = await api.renameFile({ accountId: file.accountId, path: file.path, newName });
    await refreshAll();
    setModal(null);
    setSelectedKeys([fileKey(updated)]);
    pushToast('success', 'Renamed', `“${oldName}” is now “${updated.name}”.`);
    return updated;
  };

  const deleteFiles = async (targets: RemoteFile[]): Promise<void> => {
    // Fold first, delete second: items play their collapse while the
    // sequential deletes run, instead of teleporting away on refresh.
    setExitingKeys(targets.map((f) => fileKey(f)));
    try {
      await sleep(280);
      for (const f of targets) {
        await api.deleteFile({ accountId: f.accountId, path: f.path });
      }
    } catch (err) {
      setExitingKeys([]);
      await refreshAll();
      throw err;
    }
    await refreshAll();
    setExitingKeys([]);
    setModal(null);
    setSelectedKeys([]);
    pushToast(
      'success',
      targets.length === 1 ? 'Item deleted' : `${targets.length} items deleted`,
      targets.length === 1
        ? `“${targets[0].name}” was removed from ${targets[0].accountName}.`
        : 'They were removed from their clouds.',
    );
  };

  const suggestMount = (req: CreateMountRequest) => api.suggestMountLocation(req);

  /* ---------------------------------------------------------------- */
  /* Mounts, settings, maintenance                                    */
  /* ---------------------------------------------------------------- */

  const mountAll = async (): Promise<void> => {
    const existing = mounts.find((m) => m.scope === 'all');
    if (existing) {
      navigate({ view: 'mounts', accountId: null, path: '/' });
      pushToast('info', 'All clouds is already mounted', `Live at ${existing.location}`);
      return;
    }
    try {
      const rec = await api.createMount({ scope: 'all', mode: 'auto' });
      await refreshAll();
      navigate({ view: 'mounts', accountId: null, path: '/' });
      pushToast('success', `Mounted “${rec.scopeName}”`, `Available at ${rec.location}`);
    } catch (err) {
      toastError(err, 'Couldn’t mount all clouds');
    }
  };

  // Throws on failure so confirmation dialogs can surface the error inline.
  const unmountMount = async (id: string): Promise<void> => {
    const mount = mounts.find((m) => m.id === id);
    await api.unmountMount({ id });
    await refreshAll();
    setModal(null);
    pushToast(
      'info',
      `Unmounted “${mount?.scopeName ?? 'drive'}”`,
      'The drive was ejected and its mount configuration kept — mount it again any time. Cached files stay in the local cache until you clear it.',
    );
  };

  // Throws on failure so the confirmation dialog can surface the error inline.
  const startMountConfig = async (id: string): Promise<void> => {
    const rec = await api.startMountConfig({ id });
    await refreshAll();
    setModal(null);
    pushToast(
      'success',
      `Mounted “${rec.scopeName}”`,
      rec.mode === 'fuse' ? `Available at ${rec.location}` : `Serving WebDAV at ${rec.location}`,
    );
  };

  // Throws on failure so confirmation dialogs can surface the error inline.
  const deleteMountConfig = async (id: string): Promise<void> => {
    const cfg = mountConfigs.find((c) => c.id === id);
    await api.deleteMountConfig({ id });
    await refreshAll();
    setModal(null);
    pushToast(
      'success',
      'Mount configuration deleted',
      `The local mount setup for “${cfg?.scopeName ?? 'this cloud'}” was removed. Its cloud files were not touched.`,
    );
  };

  const updateMountConfig = async (id: string, req: { mode: MountMode; location?: string }): Promise<void> => {
    await api.updateMountConfig({ id, mode: req.mode, location: req.location });
    await refreshAll();
    setModal(null);
    pushToast('success', 'Mount configuration updated', 'The saved setup now uses the new mode.');
  };

  const clearRecent = async (): Promise<void> => {
    try {
      await api.clearRecent();
      await refreshAll();
      setSelectedKeys([]);
      pushToast('success', 'Recent activity cleared', 'Files themselves were not changed.');
    } catch (err) {
      toastError(err);
    }
  };

  const refreshTransfersNow = async (): Promise<void> => {
    const [list, summary] = await Promise.all([api.listTransfers(80), api.getTransferSummary()]);
    setTransfers(list);
    setTransferSummary(summary);
  };

  const pauseTransfer = async (id: string): Promise<void> => {
    try {
      await api.pauseTransfer({ id });
      await refreshTransfersNow();
    } catch (err) {
      toastError(err, 'Couldn’t pause transfer');
    }
  };

  const resumeTransfer = async (id: string): Promise<void> => {
    try {
      await api.resumeTransfer({ id });
      await refreshTransfersNow();
    } catch (err) {
      toastError(err, 'Couldn’t resume transfer');
    }
  };

  const cancelTransfer = async (id: string): Promise<void> => {
    try {
      await api.cancelTransfer({ id });
      await refreshTransfersNow();
    } catch (err) {
      toastError(err, 'Couldn’t stop transfer');
    }
  };

  const retryTransfer = async (id: string, restart: boolean): Promise<void> => {
    try {
      await api.retryTransfer({ id, restart });
      await refreshTransfersNow();
    } catch (err) {
      toastError(err, restart ? 'Couldn’t restart transfer' : 'Couldn’t resume transfer');
    }
  };

  const clearTransferHistory = async (): Promise<void> => {
    try {
      await api.clearTransferHistory();
      const [list, summary] = await Promise.all([api.listTransfers(80), api.getTransferSummary()]);
      setTransfers(list);
      setTransferSummary(summary);
      pushToast('success', 'Transfer history cleared', 'Active transfers are still running.');
    } catch (err) {
      toastError(err, 'Couldn’t clear transfer history');
    }
  };

  const clearCache = async (kind: 'thumbnails' | 'content' | 'all'): Promise<void> => {
    const before = stats?.totalBytes ?? 0;
    try {
      const next = await api.clearCache({ kind });
      const after = await api.getCacheStats();
      setStats(after);
      const freed = Math.max(0, before - after.totalBytes);
      const title =
        kind === 'thumbnails' ? 'Thumbnails cleared' : kind === 'content' ? 'Cached files cleared' : 'Cache cleared';
      if (freed > 0) {
        pushToast('success', title, `${formatBytes(freed)} freed · ${formatBytes(next.totalBytes)} now in use.`);
      } else {
        pushToast('info', `${title} — nothing to free`, 'Those files are already gone or pinned for offline use.');
      }
    } catch (err) {
      toastError(err, 'Couldn’t clear the cache');
    }
  };

  const setSetting = async (patch: Partial<Settings>): Promise<void> => {
    try {
      const next = await api.updateSettings(patch);
      setSettings(next);
      setThemeModeState(next.theme);
      setStats(await api.getCacheStats());
    } catch (err) {
      toastError(err, 'Couldn’t save that setting');
    }
  };

  const previewSkin = (nextSkin: Skin): void => {
    setSkin(nextSkin);
    setPaletteOpen(false);
    if (devTools) syncQueryParams(nextSkin, themeMode === 'system' ? null : themeMode);
  };

  const setTheme = async (mode: ThemeMode): Promise<void> => {
    setThemeModeState(mode);
    await setSetting({ theme: mode });
    if (devTools) syncQueryParams(skin, mode === 'system' ? null : mode);
  };

  const toggleTheme = async (): Promise<void> => {
    const next: ThemeMode = resolvedTheme === 'dark' ? 'light' : 'dark';
    await setTheme(next);
    pushToast('info', `${next === 'dark' ? 'Dark' : 'Light'} theme on`, 'You can also follow the system setting in Settings → Appearance.');
  };

  const toggleTransparency = async (): Promise<void> => {
    const nextOn = !transparencyOn;
    await setSetting({ reduceTransparency: !nextOn });
    if (devTools) syncQueryParams(skin, themeMode === 'system' ? null : themeMode, nextOn);
  };

  const toggleSidebar = (): void => setSidebarCollapsed((v) => !v);

  const removeLocalData = async (): Promise<void> => {
    try {
      await api.removeLocalData();
      const [nextSettings, nextStats, accs, mnts, cfgs, favs, rec] = await Promise.all([
        api.getSettings(),
        api.getCacheStats(),
        api.listAccounts(),
        api.listMounts(),
        api.listMountConfigs(),
        api.listFavorites(),
        api.listRecent(),
      ]);
      navTokenRef.current += 1;
      searchTokenRef.current += 1;
      setSettings(nextSettings);
      setThemeModeState(nextSettings.theme);
      setStats(nextStats);
      setAccounts(accs);
      setMounts(mnts);
      setMountConfigs(cfgs);
      setFavorites(favs);
      setRecent(rec);
      setFiles([]);
      setCurrentFolder(null);
      setSelectedKeys([]);
      setSearchQuery('');
      setSearchActive(false);
      setSearchResults([]);
      setSearching(false);
      setTransfers([]);
      setTransferSummary(null);
      setInspectorOpen(false);
      setInspectorTab('details');
      setFiles([]);
      locRef.current = ROOT;
      setNav({ stack: [ROOT], index: 0 });
      setLoading(false);
      setModal(null);
      if (devTools) {
        syncQueryParams(skin, nextSettings.theme === 'system' ? null : nextSettings.theme, !nextSettings.reduceTransparency);
      }
      pushToast('success', 'Local data removed', 'SkyFiles was reset on this computer. Your cloud files were not touched.');
    } catch (err) {
      toastError(err, 'Couldn’t remove local data');
    }
  };

  /* ---------------------------------------------------------------- */
  /* Boot                                                             */
  /* ---------------------------------------------------------------- */

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [info, settingsRes, providerRes, accountsRes, mountsRes, mountCfgsRes, statsRes, favsRes, recRes] =
          await Promise.all([
            api.getPlatformInfo(),
            api.getSettings(),
            api.listProviders(),
            api.listAccounts(),
            api.listMounts(),
            api.listMountConfigs(),
            api.getCacheStats(),
            api.listFavorites(),
            api.listRecent(),
          ]);

        let nextSettings = settingsRes;
        let nextStats = statsRes;
        const q = bootQuery;
        const dev = showDevTools();
        if (q.theme && q.theme !== settingsRes.theme) {
          nextSettings = await api.updateSettings({ theme: q.theme });
        }
        if (q.transparency !== undefined && settingsRes.reduceTransparency !== !q.transparency) {
          nextSettings = await api.updateSettings({ reduceTransparency: !q.transparency });
          nextStats = await api.getCacheStats();
        }

        const resolvedSkin: Skin =
          q.platform ?? (dev ? bootPrefs.platform : undefined) ?? info.skin;

        // Deep links (also used by the design review screenshots):
        //   ?view=mounts|favorites|recent|settings
        //   ?account=acc-gdrive&path=/Documents&file=/Documents/notes.md
        const params = new URLSearchParams(window.location.search);
        const viewParam = params.get('view');
        let initial: NavLocation = { ...ROOT };
        if (viewParam && (VIEWS as string[]).includes(viewParam)) {
          initial = { view: viewParam as ViewName, accountId: null, path: '/' };
        }
        const accParam = params.get('account');
        const pathParam = params.get('path');
        const fileParam = params.get('file');
        let selectKey: string | null = null;
        if (accParam && accountsRes.some((a) => a.id === accParam)) {
          let folder =
            pathParam ??
            (fileParam ? parentPath(fileParam.startsWith('/') ? fileParam : `/${fileParam}`) : '/');
          if (!folder.startsWith('/')) folder = `/${folder}`;
          initial = { view: 'files', accountId: accParam, path: folder };
          if (fileParam) {
            const fp = fileParam.startsWith('/') ? fileParam : `/${fileParam}`;
            selectKey = fileKey({ accountId: accParam, path: fp });
          }
        }

        let listing: ListingBundle = {};
        if (initial.view === 'files' || initial.view === 'favorites' || initial.view === 'recent') {
          setLoading(true);
          try {
            listing = await fetchListing(initial, MIN_NAV_DELAY);
          } catch (err) {
            console.error(err);
          }
        }

        try {
          await document.fonts?.ready;
        } catch {
          /* fonts API optional */
        }
        if (cancelled) return;

        setPlatformInfo(info);
        setDevTools(dev);
        setSkin(resolvedSkin);
        setSettings(nextSettings);
        setThemeModeState(nextSettings.theme);
        setProviders(providerRes);
        setAccounts(accountsRes);
        setMounts(mountsRes);
        setMountConfigs(mountCfgsRes);
        setStats(nextStats);
        setFavorites(favsRes);
        setRecent(recRes);
        locRef.current = initial;
        setNav({ stack: [initial], index: 0 });
        applyListing(listing);
        const inspectorParam = params.get('inspector');
        if (inspectorParam === '0') setInspectorOpen(false);
        if (inspectorParam === '1' || inspectorParam === 'transfers') setInspectorOpen(true);
        if (inspectorParam === 'transfers' || params.get('tab') === 'transfers') {
          setInspectorOpen(true);
          setInspectorTab('transfers');
        }
        if (selectKey) {
          setSelectedKeys([selectKey]);
          if (inspectorParam !== '0') setInspectorOpen(true);
        }
        setLoading(false);
        if (String(initial.view) !== 'settings') {
          const modalParam = params.get('modal');
          const scopeParam = params.get('scope') ?? undefined;
          const modeParam = params.get('mode');
          if (modalParam === 'addCloud') setModal({ type: 'addCloud' });
          else if (modalParam === 'mount') {
            setModal({
              type: 'mount',
              scope: scopeParam,
              mode:
                modeParam === 'auto' || modeParam === 'fuse' || modeParam === 'webdav'
                  ? modeParam
                  : undefined,
            });
          } else if (modalParam === 'uninstall') setModal({ type: 'uninstall' });
          if (params.get('palette') === '1') setPaletteOpen(true);
        }
        setBooted(true);
      } catch (err) {
        console.error(err);
        if (!cancelled) setBooted(true);
      }
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  /* ---------------------------------------------------------------- */
  /* Live transfer polling (1s, silent, skips no-op updates)          */
  /* ---------------------------------------------------------------- */

  useEffect(() => {
    if (!booted) return;
    let cancelled = false;
    let timer = 0;
    const poll = async (): Promise<void> => {
      if (cancelled) return;
      try {
        const [list, summary] = await Promise.all([api.listTransfers(80), api.getTransferSummary()]);
        if (cancelled) return;
        const listJson = JSON.stringify(list);
        setTransfers((prev) => (JSON.stringify(prev) === listJson ? prev : list));
        setTransferSummary((prev) => (JSON.stringify(prev) === JSON.stringify(summary) ? prev : summary));
      } catch {
        /* keep the last snapshot; the next tick retries */
      }
      if (!cancelled) timer = window.setTimeout(() => void poll(), 1000);
    };
    void poll();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [booted]);

  /* ---------------------------------------------------------------- */
  /* Context value                                                    */
  /* ---------------------------------------------------------------- */

  const value: AppContextValue = {
    booted,
    skin,
    themeMode,
    resolvedTheme,
    transparencyOn,
    devTools,
    platformInfo,
    settings,
    providers,
    accounts,
    mounts,
    mountConfigs,
    stats,
    favorites,
    recent,
    transfers,
    transferSummary,
    loc,
    canBack: nav.index > 0 || searchActive,
    canForward: nav.index < nav.stack.length - 1 && !searchActive,
    loading,
    files,
    currentFolder,
    pool,
    orderedFiles,
    folderLockedBy,
    currentAccount,
    searchQuery,
    searchActive,
    searching,
    searchResults,
    searchInputRef,
    viewMode,
    sortKey,
    sortDir,
    sidebarCollapsed,
    toggleSidebar,
    selectedKeys,
    selectMode,
    exitingKeys,
    selectedFiles,
    primaryFile,
    inspectorOpen,
    inspectorTab,
    toasts,
    modal,
    modalExiting,
    paletteOpen,
    contextMenu,
    previewSkin,
    setTheme,
    toggleTheme,
    toggleTransparency,
    setSetting,
    navigate,
    goBack,
    goForward,
    goToAccount,
    setViewMode,
    setSort,
    focusSearch,
    changeSearch,
    clearSearch,
    selectFile,
    setSelectMode,
    toggleSelectMode,
    clearSelection,
    openContextMenu,
    closeContextMenu,
    openModal,
    closeModal,
    setPaletteOpen: setPaletteOpenSafe,
    toggleInspector,
    setInspectorOpen: setInspectorOpenSafe,
    setInspectorTab,
    openTransfersPanel,
    dismissToast,
    pushToast,
    toastError,
    openItem,
    previewFile,
    revealFile,
    openExternally,
    openLightbox,
    toggleFavorite,
    toggleFavoriteSelection,
    togglePin,
    togglePinSelection,
    downloadFile,
    downloadSelection,
    copyPathSelection,
    copyText,
    uploadToCurrent,
    uploading,
    addCloud,
    createMount,
    createFolderInCurrent,
    renameFile,
    deleteFiles,
    suggestMount,
    mountAll,
    unmountMount,
    startMountConfig,
    deleteMountConfig,
    updateMountConfig,
    clearRecent,
    clearTransferHistory,
    pauseTransfer,
    resumeTransfer,
    cancelTransfer,
    retryTransfer,
    clearCache,
    removeLocalData,
  };

  return <AppContext.Provider value={value}>{children}</AppContext.Provider>;
}
