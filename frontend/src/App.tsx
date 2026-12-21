import { useEffect, useRef, useState } from 'react';
import { ActivityBar } from './components/ActivityBar';
import { AddCloudModal } from './components/AddCloudModal';
import { CommandPalette } from './components/CommandPalette';
import { ContextMenu } from './components/ContextMenu';
import {
  DeleteDialog,
  DeleteMountConfigDialog,
  Lightbox,
  MountConfirmDialog,
  MountInfoDialog,
  NewFolderDialog,
  RenameDialog,
  UninstallDialog,
  UnmountMountDialog,
} from './components/Dialogs';
import { FavoritesView, FilesView } from './components/FilesView';
import { Inspector } from './components/Inspector';
import { LogoMark } from './components/Logo';
import { MountDialog } from './components/MountDialog';
import { MountsPage } from './components/MountsPage';
import { RecentView } from './components/RecentView';
import { SettingsPage } from './components/SettingsPage';
import { TransfersPage } from './components/TransfersPage';
import { Sidebar } from './components/Sidebar';
import { Toasts } from './components/Toasts';
import { Toolbar } from './components/Toolbar';
import { api } from './api';
import { AppProvider, useApp } from './state/store';

function BootSplash() {
  return (
    <div className="boot-screen" role="status" aria-label="Starting SkyFiles">
      <div className="boot-card">
        <LogoMark size={56} />
        <div className="boot-title">SkyFiles</div>
        <div className="boot-tag">Every cloud, one sky.</div>
        <div className="boot-bar">
          <span />
        </div>
      </div>
    </div>
  );
}

function AppShell() {
  const {
    booted,
    loc,
    searchActive,
    inspectorOpen,
    sidebarCollapsed,
    modal,
    paletteOpen,
    contextMenu,
    selectMode,
    setSelectMode,
    primaryFile,
    selectedKeys,
    previewFile,
    setPaletteOpen,
    closeModal,
    closeContextMenu,
    focusSearch,
  } = useApp();

  const keyRef = useRef<(e: KeyboardEvent) => void>(() => {});
  keyRef.current = (e: KeyboardEvent) => {
    const mod = e.metaKey || e.ctrlKey;
    const key = e.key.toLowerCase();
    if (mod && key === 'k') {
      e.preventDefault();
      if (modal && modal.type !== 'lightbox') return;
      if (modal?.type === 'lightbox') closeModal();
      setPaletteOpen(!paletteOpen);
      return;
    }
    if (mod && key === 'f') {
      e.preventDefault();
      if (!modal && !paletteOpen) focusSearch();
      return;
    }
    // Space = Quick Look preview of the selected file (not while typing,
    // not on a focused button, and not over an open overlay).
    if (
      e.key === ' ' &&
      !modal &&
      !paletteOpen &&
      !contextMenu &&
      primaryFile &&
      !primaryFile.isDir &&
      selectedKeys.length === 1
    ) {
      const t = e.target as HTMLElement | null;
      if (!t || !t.closest('input, textarea, select, [contenteditable="true"], button')) {
        e.preventDefault();
        previewFile(primaryFile);
        return;
      }
    }
    if (e.key === 'Escape') {
      if (paletteOpen && !modal) {
        setPaletteOpen(false);
        return;
      }
      if (contextMenu) closeContextMenu();
      else if (selectMode) setSelectMode(false);
    }
  };

  useEffect(() => {
    const fn = (e: KeyboardEvent) => keyRef.current(e);
    window.addEventListener('keydown', fn);
    return () => window.removeEventListener('keydown', fn);
  }, []);

  // Expose the active backend (`mock` preview vs real `wails` desktop) so
  // CSS can reserve space only for the controls each environment draws.
  useEffect(() => {
    document.documentElement.dataset.backend = api.kind;
  }, []);

  // The inspector (Details/Activity/Transfers) respects only its own
  // open/closed state, in every view. Gating it per-view made the pane
  // vanish on navigation (Recent, Mounts, Settings) even though
  // inspectorOpen never changed. Once opened it stays mounted (with the
  // is-closed class when shut) so closing animates instead of teleporting.
  // Hooks must stay above the `!booted` early return (Rules of Hooks).
  const [inspectorEverOpened, setInspectorEverOpened] = useState(false);
  useEffect(() => {
    if (inspectorOpen) setInspectorEverOpened(true);
  }, [inspectorOpen]);
  const showInspector = inspectorEverOpened;

  if (!booted) return <BootSplash />;

  return (
    <>
      {api.kind === 'mock' ? (
        <div className="mock-mode-banner" role="status">
          Demo mode — in-memory mock data only. Nothing is stored or uploaded; open the SkyFiles app for real clouds.
        </div>
      ) : null}
      <div className="desktop-backdrop" aria-hidden="true" />
      <div
        className={`app-window${sidebarCollapsed ? ' is-sidebar-collapsed' : ''}`}
        data-view={loc.view}
        data-searching={searchActive ? 'true' : 'false'}
      >
        <div className="window-bg" aria-hidden="true">
          <span className="wall-blob wall-blob--a" />
          <span className="wall-blob wall-blob--b" />
          <span className="wall-blob wall-blob--c" />
        </div>
        <Sidebar />
        <Toolbar />
        <div className="workspace">
          <main className="main-panel" id="main-content">
            {loc.view === 'files' ? (
              <FilesView />
            ) : loc.view === 'favorites' ? (
              <FavoritesView />
            ) : loc.view === 'recent' ? (
              <RecentView />
            ) : loc.view === 'mounts' ? (
              <MountsPage />
            ) : loc.view === 'transfers' ? (
              <TransfersPage />
            ) : (
              <SettingsPage />
            )}
          </main>
          {showInspector ? <Inspector /> : null}
        </div>
        <ActivityBar />
      </div>

      <Toasts />
      <CommandPalette />
      <ContextMenu />

      {modal?.type === 'addCloud' ? <AddCloudModal /> : null}
      {modal?.type === 'mount' ? <MountDialog /> : null}
      {modal?.type === 'mountConfirm' ? <MountConfirmDialog /> : null}
      {modal?.type === 'unmountMount' ? <UnmountMountDialog /> : null}
      {modal?.type === 'deleteMountConfig' ? <DeleteMountConfigDialog /> : null}
      {modal?.type === 'mountInfo' ? <MountInfoDialog /> : null}
      {modal?.type === 'newFolder' ? <NewFolderDialog /> : null}
      {modal?.type === 'rename' ? <RenameDialog /> : null}
      {modal?.type === 'delete' ? <DeleteDialog /> : null}
      {modal?.type === 'uninstall' ? <UninstallDialog /> : null}
      {modal?.type === 'lightbox' ? <Lightbox /> : null}
    </>
  );
}

export default function App() {
  return (
    <AppProvider>
      <AppShell />
    </AppProvider>
  );
}
