import {
  File,
  FileArchive,
  FileAudio,
  FileCode2,
  FileImage,
  FileJson,
  FileSpreadsheet,
  FileText,
  Film,
  Folder,
  Palette,
  Presentation,
  type LucideIcon,
} from 'lucide-react';
import type { RemoteFile } from '../api';

export interface KindVisual {
  icon: LucideIcon;
  tone: 'sky' | 'red' | 'blue' | 'green' | 'orange' | 'teal' | 'rose' | 'amber' | 'slate' | 'stone';
  fill?: boolean;
}

const PROVIDER_COLORS: Record<string, string> = {
  gdrive: '#1A73E8',
  dropbox: '#0061FF',
  onedrive: '#0F6CBD',
  s3: '#E8730C',
  webdav: '#0D9488',
  local: '#4F8BE8',
  demo: '#0EA5E9',
};

export function providerColor(provider: string): string {
  return PROVIDER_COLORS[provider] ?? '#0EA5E9';
}

/** Icon + tonal tint for a file/folder, shared by the list view, inspector and menus. */
export function kindVisual(file: RemoteFile): KindVisual {
  if (file.isDir) return { icon: Folder, tone: 'sky', fill: true };
  const art = file.preview?.art;
  const ext = file.name.includes('.') ? file.name.toLowerCase().split('.').pop() ?? '' : '';
  switch (art) {
    case 'image':
      return { icon: FileImage, tone: 'teal' };
    case 'video':
      return { icon: Film, tone: 'rose' };
    case 'document':
      if (ext === 'pdf') return { icon: FileText, tone: 'red' };
      return { icon: FileText, tone: 'blue' };
    case 'spreadsheet':
      return { icon: FileSpreadsheet, tone: 'green' };
    case 'slides':
      return { icon: Presentation, tone: 'orange' };
    case 'design':
      return { icon: Palette, tone: 'amber' };
    case 'archive':
      return { icon: FileArchive, tone: 'stone' };
    case 'audio':
      return { icon: FileAudio, tone: 'sky' };
    case 'code':
      return { icon: ext === 'json' ? FileJson : FileCode2, tone: 'teal' };
    case 'text':
      return { icon: FileText, tone: 'slate' };
    default:
      break;
  }
  switch (ext) {
    case 'pdf':
      return { icon: FileText, tone: 'red' };
    case 'png':
    case 'jpg':
    case 'jpeg':
    case 'gif':
    case 'webp':
    case 'heic':
      return { icon: FileImage, tone: 'teal' };
    case 'mp4':
    case 'mov':
    case 'webm':
    case 'mkv':
      return { icon: Film, tone: 'rose' };
    case 'xlsx':
    case 'xls':
    case 'csv':
    case 'numbers':
      return { icon: FileSpreadsheet, tone: 'green' };
    case 'pptx':
    case 'key':
    case 'ppt':
      return { icon: Presentation, tone: 'orange' };
    case 'zip':
    case 'rar':
    case '7z':
    case 'tar':
    case 'gz':
    case 'dmg':
      return { icon: FileArchive, tone: 'stone' };
    case 'mp3':
    case 'wav':
    case 'flac':
    case 'm4a':
      return { icon: FileAudio, tone: 'sky' };
    case 'md':
    case 'txt':
    case 'rtf':
      return { icon: FileText, tone: 'slate' };
    case 'json':
      return { icon: FileJson, tone: 'teal' };
    case 'html':
    case 'css':
    case 'js':
    case 'ts':
    case 'tsx':
    case 'py':
    case 'go':
    case 'sh':
      return { icon: FileCode2, tone: 'teal' };
    case 'doc':
    case 'docx':
    case 'odt':
    case 'pages':
      return { icon: FileText, tone: 'blue' };
    case 'svg':
    case 'fig':
    case 'sketch':
    case 'psd':
      return { icon: Palette, tone: 'amber' };
    default:
      return { icon: File, tone: 'slate' };
  }
}

/** Short human kind label used in lists and the inspector. */
export function kindOf(file: RemoteFile): string {
  if (file.isDir) return 'Folder';
  if (file.kind) return file.kind;
  const ext = file.name.includes('.') ? file.name.toLowerCase().split('.').pop() ?? '' : '';
  return ext ? `${ext.toUpperCase()} file` : 'File';
}

/** First part of a folder summary ("6 items · 12.4 MB" → "6 items"). */
export function folderCountLabel(file: RemoteFile): string {
  const summary = file.preview?.summary;
  if (summary) return summary.split('·')[0].trim();
  return 'Folder';
}
