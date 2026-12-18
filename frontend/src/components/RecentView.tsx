import { ChevronRight, Clock3, History, Trash2 } from 'lucide-react';
import type { RecentItem } from '../api';
import { cx } from '../lib/cx';
import { dayGroup, formatDateTime, pluralize, relativeTime } from '../lib/format';
import { useApp } from '../state/store';
import { EmptyState } from './EmptyState';
import { FileGlyph, RowsSkeleton } from './FileItems';
import { ProviderGlyph } from './ProviderGlyph';

const ACTION_TEXT: Record<string, string> = {
  opened: 'Opened',
  previewed: 'Previewed',
  edited: 'Edited',
  downloaded: 'Downloaded',
  uploaded: 'Uploaded',
  created: 'Created',
};

type GroupName = 'Today' | 'Yesterday' | 'Earlier this week' | 'Earlier';
const GROUP_ORDER: GroupName[] = ['Today', 'Yesterday', 'Earlier this week', 'Earlier'];

export function RecentView() {
  const { recent, loading, navigate, revealFile, clearRecent, pushToast } = useApp();

  const groups: { name: GroupName; items: RecentItem[] }[] = GROUP_ORDER.map((name) => ({
    name,
    items: recent.filter((r) => dayGroup(r.entry.at) === name),
  })).filter((g) => g.items.length > 0);

  const openRecent = (item: RecentItem) => {
    if (!item.file) {
      pushToast('error', 'That file is no longer available', `“${item.entry.name}” was moved or deleted from ${item.entry.path.split('/')[1] ?? 'its cloud'}.`);
      return;
    }
    revealFile(item.file);
  };

  return (
    <div className="files-view">
      <div className="files-head">
        <div className="files-head-text">
          <h1 className="page-title">Recent</h1>
          <p className="page-sub">
            {loading
              ? 'Loading recent activity…'
              : recent.length === 0
                ? 'Files you open, preview, edit or download show up here'
                : `${pluralize(recent.length, 'item')} you opened, edited or downloaded recently`}
          </p>
        </div>
        <div className="files-head-tools">
          <button
            type="button"
            className="btn btn-secondary btn-sm btn-danger-ghost"
            onClick={() => void clearRecent()}
            disabled={recent.length === 0 || loading}
            title={recent.length === 0 ? 'Nothing to clear' : 'Clear recent activity'}
          >
            <Trash2 size={14} /> Clear recent
          </button>
        </div>
      </div>

      <div className="files-scroll">
        {loading ? (
          <RowsSkeleton rows={6} />
        ) : recent.length === 0 ? (
          <EmptyState
            art="clock"
            title="No recent activity"
            body="Open, preview, edit or download a file and it will appear here, grouped by day, so you can jump back from any cloud."
          >
            <button type="button" className="btn btn-primary" onClick={() => navigate({ view: 'files', accountId: null, path: '/' })}>
              <Clock3 size={15} /> Browse files
            </button>
          </EmptyState>
        ) : (
          <div className="recent-groups">
            {groups.map((group) => (
              <section className="recent-group" key={group.name} aria-label={group.name}>
                <div className="recent-group-head">
                  <h2>{group.name}</h2>
                  <span>{pluralize(group.items.length, 'item')}</span>
                </div>
                <div className="recent-list">
                  {group.items.map((item) => {
                    const file = item.file;
                    const action = item.entry.action;
                    return (
                      <button
                        key={`${item.entry.path}-${item.entry.at}`}
                        type="button"
                        className={cx('recent-row', !file && 'is-missing')}
                        onClick={() => openRecent(item)}
                        title={
                          file
                            ? `Show “${item.entry.name}” in ${file.accountName}`
                            : 'This file is no longer available'
                        }
                      >
                        {file ? (
                          <FileGlyph file={file} size={32} />
                        ) : (
                          <span className="file-glyph tone-slate" style={{ width: 32, height: 32, borderRadius: 10 }}>
                            <History size={16} />
                          </span>
                        )}
                        <span className="recent-main">
                          <span className="recent-name">{item.entry.name}</span>
                          <span className="recent-meta">
                            {file ? <ProviderGlyph provider={file.provider} size={12.5} /> : null}
                            <span>{file ? file.accountName : 'Removed from cloud'}</span>
                            <span className="dot-sep">·</span>
                            <span className={cx('recent-action', `recent-action--${action}`)}>
                              {ACTION_TEXT[action] ?? action}
                            </span>
                          </span>
                        </span>
                        <span className="recent-time" title={formatDateTime(item.entry.at)}>
                          {relativeTime(item.entry.at)}
                        </span>
                        <ChevronRight size={15} className="recent-chev" />
                      </button>
                    );
                  })}
                </div>
              </section>
            ))}
          </div>
        )}
      </div>

      <div className="files-foot">
        <span>{pluralize(recent.length, 'recent item')}</span>
        <span className="foot-note">
          <History size={12} /> Recent history is stored only on this computer
        </span>
      </div>
    </div>
  );
}
