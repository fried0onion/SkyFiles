import { useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  Film,
  Loader2,
  Maximize2,
  Minimize2,
  MonitorPlay,
  Pause,
  Play,
  RotateCcw,
  Sparkles,
  Volume2,
  VolumeX,
} from 'lucide-react';
import { fileKey, type RemoteFile } from '../api';
import { cx } from '../lib/cx';
import { formatClock, parseClock } from '../lib/format';
import { useApp } from '../state/store';
import { Thumbnail } from './Thumbnail';

type Strategy = 'direct' | 'transcode' | 'demo';

function usableUrl(value: string | undefined): string {
  return typeof value === 'string' ? value.trim() : '';
}

/** Append (or replace) ?start=<seconds> on a local transcode stream URL. */
export function withTranscodeStart(url: string, seconds: number): string {
  const sec = Math.max(0, Math.floor(seconds));
  const hashIdx = url.indexOf('#');
  const raw = hashIdx >= 0 ? url.slice(0, hashIdx) : url;
  const hash = hashIdx >= 0 ? url.slice(hashIdx) : '';
  const qIdx = raw.indexOf('?');
  const path = qIdx >= 0 ? raw.slice(0, qIdx) : raw;
  const params =
    qIdx >= 0
      ? raw
          .slice(qIdx + 1)
          .split('&')
          .filter((p) => p && !/^start(=|$)/.test(p))
      : [];
  return `${path}?${[`start=${sec}`, ...params].join('&')}${hash}`;
}

function chooseSource(
  engine: 'auto' | 'mpv' | 'transcode',
  file: RemoteFile,
): { strategy: Strategy; url: string } {
  const media = usableUrl(file.mediaUrl);
  const transcode = usableUrl(file.transcodeUrl);
  if (!media && !transcode) return { strategy: 'demo', url: '' };
  if (engine === 'transcode') {
    return transcode
      ? { strategy: 'transcode', url: transcode }
      : { strategy: 'direct', url: media };
  }
  if (engine === 'mpv') {
    if (media) return { strategy: 'direct', url: media };
    return { strategy: 'transcode', url: transcode };
  }
  // auto: prefer WebView-compatible direct playback, then in-app ffmpeg transcode
  if (file.playback?.webViewCompatible && media) return { strategy: 'direct', url: media };
  if (transcode) return { strategy: 'transcode', url: transcode };
  if (media) return { strategy: 'direct', url: media };
  return { strategy: 'demo', url: '' };
}

function engineLabel(
  engine: 'auto' | 'mpv' | 'transcode',
  strategy: Strategy,
  file: RemoteFile,
): string {
  if (engine === 'mpv') return 'MPV (not yet available)';
  if (engine === 'transcode') return 'Local transcode (in-app)';
  if (strategy === 'transcode') return 'Auto · Local transcode';
  if (strategy === 'direct') return 'Auto · WebView';
  // demo/no stream: reflect what Auto would pick from the media probe
  if (file.playback && (!file.playback.webViewCompatible || file.playback.recommendedEngine === 'transcode')) {
    return 'Local transcode (in-app)';
  }
  return 'Auto · WebView';
}

function engineTitle(
  engine: 'auto' | 'mpv' | 'transcode',
  strategy: Strategy,
  file: RemoteFile,
): string {
  const label = engineLabel(engine, strategy, file);
  const reason = file.playback?.reason;
  const parts = [label];
  if (reason) parts.push(reason);
  if (engine === 'mpv') parts.push('MPV embedded engine activates when the native host is available.');
  return parts.join(' · ');
}

export function VideoPlayer({ file }: { file: RemoteFile }) {
  const { settings } = useApp();
  const engineSetting = settings?.videoPlayerEngine ?? 'auto';
  const mediaUrl = usableUrl(file.mediaUrl);
  const transcodeUrl = usableUrl(file.transcodeUrl);
  const playback = file.playback;
  const knownDuration = playback?.durationSec || parseClock(file.preview?.duration) || 0;
  const aspectRatio =
    playback?.width && playback?.height ? `${playback.width} / ${playback.height}` : '16 / 9';
  const sig = `${fileKey(file)}|${engineSetting}`;
  const initial = chooseSource(engineSetting, file);

  const [strategy, setStrategy] = useState<Strategy>(initial.strategy);
  const [activeUrl, setActiveUrl] = useState(initial.url);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(
    knownDuration || (initial.strategy === 'demo' ? 120 : 0),
  );
  const [scrub, setScrub] = useState<number | null>(null);
  const [volume, setVolume] = useState(1);
  const [muted, setMuted] = useState(false);
  const [loading, setLoading] = useState(initial.strategy !== 'demo');
  const [error, setError] = useState<string | null>(null);
  const [fellBack, setFellBack] = useState(false);
  const [isFullscreen, setIsFullscreen] = useState(false);

  const videoRef = useRef<HTMLVideoElement>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const transcodeOffsetRef = useRef(0);
  const playingRef = useRef(false);
  const scrubRef = useRef<number | null>(null);
  const sigRef = useRef(sig);
  playingRef.current = playing;
  scrubRef.current = scrub;

  /* Reset when the file or engine preference changes. */
  useEffect(() => {
    if (sigRef.current === sig) return;
    sigRef.current = sig;
    const next = chooseSource(engineSetting, file);
    setStrategy(next.strategy);
    setActiveUrl(next.url);
    setReloadNonce((n) => n + 1);
    transcodeOffsetRef.current = 0;
    setPlaying(false);
    setCurrentTime(0);
    setDuration(knownDuration || (next.strategy === 'demo' ? 120 : 0));
    setScrub(null);
    setError(null);
    setFellBack(false);
    setLoading(next.strategy !== 'demo');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig]);

  /* Volume & mute reflect into the real <video> element. */
  useEffect(() => {
    const el = videoRef.current;
    if (!el) return;
    el.volume = volume;
    el.muted = muted;
  }, [volume, muted, activeUrl, strategy, reloadNonce]);

  /* Simulated demo playback timer (mock files have no media bytes). */
  useEffect(() => {
    if (strategy !== 'demo' || !playing || duration <= 0) return;
    let last = performance.now();
    const id = window.setInterval(() => {
      const now = performance.now();
      const dt = (now - last) / 1000;
      last = now;
      setCurrentTime((t) => Math.min(duration, t + dt));
    }, 180);
    return () => window.clearInterval(id);
  }, [strategy, playing, duration]);

  useEffect(() => {
    if (strategy === 'demo' && playing && duration > 0 && currentTime >= duration - 0.01) {
      setPlaying(false);
      setCurrentTime(duration);
    }
  }, [strategy, playing, currentTime, duration]);

  useEffect(() => {
    const onChange = () => setIsFullscreen(document.fullscreenElement === containerRef.current);
    document.addEventListener('fullscreenchange', onChange);
    return () => document.removeEventListener('fullscreenchange', onChange);
  }, []);

  const togglePlay = (): void => {
    if (error) return;
    if (strategy === 'demo') {
      if (!playing && currentTime >= duration - 0.01) setCurrentTime(0);
      setPlaying((p) => !p);
      return;
    }
    const el = videoRef.current;
    if (!el) return;
    if (el.paused) {
      void el
        .play()
        .then(() => {
          setPlaying(true);
          setError(null);
        })
        .catch(() => setPlaying(false));
    } else {
      el.pause();
      setPlaying(false);
    }
  };

  const seekTo = (target: number): void => {
    const limit = duration > 0 ? duration : target;
    const clamped = Math.min(limit, Math.max(0, target));
    if (strategy === 'demo') {
      setCurrentTime(clamped);
      setScrub(null);
      return;
    }
    if (strategy === 'direct') {
      const el = videoRef.current;
      if (el) {
        try {
          el.currentTime = clamped;
        } catch {
          /* ignore invalid readyState */
        }
      }
      setCurrentTime(clamped);
      setScrub(null);
      return;
    }
    // Local transcode stream: seek by reloading with ?start=<seconds>
    const offset = Math.floor(clamped);
    transcodeOffsetRef.current = offset;
    setCurrentTime(offset);
    setScrub(null);
    setActiveUrl(withTranscodeStart(transcodeUrl, offset));
    setReloadNonce((n) => n + 1);
    setLoading(true);
    setError(null);
  };

  const handleRangeChange = (value: number): void => {
    if (strategy === 'transcode') {
      setScrub(value);
      return;
    }
    seekTo(value);
  };

  const commitRange = (): void => {
    if (strategy === 'transcode' && scrubRef.current != null) {
      seekTo(scrubRef.current);
    } else {
      setScrub(null);
    }
  };

  const tryTranscode = (): void => {
    if (!transcodeUrl) return;
    transcodeOffsetRef.current = 0;
    setStrategy('transcode');
    setActiveUrl(transcodeUrl);
    setReloadNonce((n) => n + 1);
    setCurrentTime(0);
    setScrub(null);
    setError(null);
    setFellBack(false);
    setLoading(true);
  };

  const retry = (): void => {
    setError(null);
    setLoading(true);
    if (strategy === 'transcode' && transcodeUrl) {
      const offset = Math.floor(currentTime);
      transcodeOffsetRef.current = offset;
      setActiveUrl(withTranscodeStart(transcodeUrl, offset));
    }
    setReloadNonce((n) => n + 1);
  };

  const toggleFullscreen = (): void => {
    const el = containerRef.current;
    if (!el) return;
    if (document.fullscreenElement) {
      void document.exitFullscreen?.().catch(() => undefined);
    } else if (el.requestFullscreen) {
      void el.requestFullscreen().catch(() => undefined);
    }
  };

  const handleLoadedMetadata = (): void => {
    const el = videoRef.current;
    if (!el) return;
    const base = strategy === 'transcode' ? transcodeOffsetRef.current : 0;
    if (strategy === 'transcode') {
      const remaining = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : 0;
      const total = knownDuration || (remaining > 0 ? Math.round(base + remaining) : base || duration);
      setDuration(total || base || 0);
      setCurrentTime(base);
    } else {
      const total =
        Number.isFinite(el.duration) && el.duration > 0 ? el.duration : knownDuration || duration;
      setDuration(total || 0);
      setCurrentTime(el.currentTime || 0);
    }
    setLoading(false);
    if (playingRef.current) {
      void el.play().catch(() => setPlaying(false));
    }
  };

  const handleTimeUpdate = (): void => {
    const el = videoRef.current;
    if (!el) return;
    if (scrubRef.current != null) return;
    const base = strategy === 'transcode' ? transcodeOffsetRef.current : 0;
    setCurrentTime(base + (el.currentTime || 0));
  };

  const handleError = (): void => {
    const el = videoRef.current;
    const code = el?.error?.code;
    if (strategy === 'direct' && transcodeUrl) {
      const offset = Math.floor(currentTime);
      transcodeOffsetRef.current = offset;
      setStrategy('transcode');
      setActiveUrl(withTranscodeStart(transcodeUrl, offset));
      setReloadNonce((n) => n + 1);
      setFellBack(true);
      setLoading(true);
      setError(null);
      return;
    }
    setLoading(false);
    setPlaying(false);
    const message =
      code === 2
        ? 'Network error while streaming from SkyFiles Engine. Check the connection and try again.'
        : code === 3
          ? 'This video format can’t be decoded by the embedded WebView.'
          : code === 4
            ? 'This video source isn’t supported in the in-app player.'
            : 'SkyFiles couldn’t load this video stream in-app.';
    setError(message);
  };

  const isDemo = strategy === 'demo';
  const noMediaSource = !mediaUrl;
  const displayTime = Math.min(duration || Infinity, Math.max(0, scrub ?? currentTime));
  const seekMax = Math.max(duration, 0.1);
  const seekPct = duration > 0 ? Math.min(100, Math.max(0, (displayTime / duration) * 100)) : 0;
  const volumePct = (muted ? 0 : volume) * 100;
  const engineText = engineLabel(engineSetting, strategy, file);

  const notes: string[] = [];
  if (isDemo && noMediaSource) {
    notes.push('Demo preview · real playback streams in-app from SkyFiles Engine');
  }
  if (engineSetting === 'mpv') {
    notes.push('MPV embedded engine activates when the native host is available');
  }
  if (fellBack) {
    notes.push('Switched to local transcode for compatibility');
  }

  return (
    <div
      className={cx(
        'video-player',
        `video-player--${strategy}`,
        playing && 'is-playing',
        error && 'has-error',
      )}
      ref={containerRef}
      data-strategy={strategy}
      data-engine={engineText}
    >
      <div className="video-stage" style={{ aspectRatio }}>
        {isDemo ? (
          <div className="video-demo-art" aria-hidden="true">
            <Thumbnail file={file} />
          </div>
        ) : (
          <video
            key={`${strategy}:${activeUrl}:${reloadNonce}`}
            ref={videoRef}
            className="video-el"
            src={activeUrl}
            playsInline
            preload="auto"
            onClick={togglePlay}
            onDoubleClick={toggleFullscreen}
            onLoadedMetadata={handleLoadedMetadata}
            onTimeUpdate={handleTimeUpdate}
            onPlay={() => {
              setPlaying(true);
              setLoading(false);
            }}
            onPause={() => {
              if (!videoRef.current?.ended) setPlaying(false);
            }}
            onWaiting={() => setLoading(true)}
            onCanPlay={() => setLoading(false)}
            onPlaying={() => {
              setLoading(false);
              setPlaying(true);
            }}
            onEnded={() => {
              setPlaying(false);
              setCurrentTime(duration);
            }}
            onError={handleError}
          />
        )}

        <div className="video-vignette" aria-hidden="true" />

        <div className="video-top-badges">
          {isDemo ? (
            <span className="video-badge video-badge--demo">
              <Sparkles size={11} strokeWidth={2.2} /> Demo playback
            </span>
          ) : null}
          {fellBack ? <span className="video-badge video-badge--fallback">Local transcode fallback</span> : null}
          <span className="video-engine-chip" title={engineTitle(engineSetting, strategy, file)}>
            {strategy === 'transcode' && !isDemo ? <Film size={12.5} /> : <MonitorPlay size={12.5} />}
            <span>{engineText}</span>
          </span>
        </div>

        {!isDemo && loading && !error ? (
          <div className="video-loading" role="status">
            <Loader2 size={26} className="spin" />
            <span>Buffering in-app stream…</span>
          </div>
        ) : null}

        {error ? (
          <div className="video-error" role="alert">
            <span className="video-error-icon" aria-hidden="true">
              <AlertTriangle size={22} />
            </span>
            <strong>Couldn’t play this video in-app</strong>
            <p>{error}</p>
            <div className="video-error-actions">
              {transcodeUrl && strategy !== 'transcode' ? (
                <button type="button" className="lb-btn video-error-btn" onClick={tryTranscode}>
                  <Film size={14} /> Try local transcode
                </button>
              ) : null}
              <button type="button" className="lb-btn video-error-btn" onClick={retry}>
                <RotateCcw size={14} /> Retry
              </button>
            </div>
          </div>
        ) : null}

        {!error && !loading && !playing ? (
          <button
            type="button"
            className="video-center-btn"
            onClick={togglePlay}
            aria-label="Play video"
            title="Play"
          >
            <Play size={28} fill="currentColor" strokeWidth={0} />
          </button>
        ) : null}

        {isDemo && !error && !loading ? (
          <div className="video-demo-status" aria-hidden="true">
            <span className="video-demo-dot" />
            <span>{playing ? 'Simulated in-app playback' : 'Ready · paused'}</span>
          </div>
        ) : null}

        {!error ? (
          <div className="video-controls" onClick={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()}>
            <div className="video-timeline">
              <span className="video-time">{formatClock(displayTime)}</span>
              <input
                type="range"
                className="video-range video-range--seek"
                min={0}
                max={seekMax}
                step={strategy === 'transcode' ? 1 : 0.1}
                value={Math.min(displayTime, seekMax)}
                onChange={(e) => handleRangeChange(Number(e.target.value))}
                onPointerUp={commitRange}
                onTouchEnd={commitRange}
                onKeyUp={commitRange}
                onBlur={commitRange}
                aria-label="Seek"
                style={{ ['--pct' as string]: `${seekPct}%` }}
              />
              <span className="video-time">{formatClock(duration)}</span>
            </div>

            <div className="video-control-row">
              <button
                type="button"
                className="video-ctrl"
                onClick={togglePlay}
                aria-label={playing ? 'Pause' : 'Play'}
                title={playing ? 'Pause' : 'Play'}
              >
                {playing ? <Pause size={16.5} /> : <Play size={16.5} />}
              </button>
              <button
                type="button"
                className="video-ctrl"
                onClick={() => setMuted((m) => !m)}
                aria-label={muted ? 'Unmute' : 'Mute'}
                title={muted ? 'Unmute' : 'Mute'}
              >
                {muted || volume === 0 ? <VolumeX size={16} /> : <Volume2 size={16} />}
              </button>
              <input
                type="range"
                className="video-range video-range--volume"
                min={0}
                max={1}
                step={0.05}
                value={muted ? 0 : volume}
                onChange={(e) => {
                  const next = Number(e.target.value);
                  setVolume(next);
                  setMuted(next === 0);
                }}
                aria-label="Volume"
                style={{ ['--pct' as string]: `${volumePct}%` }}
              />
              <span className="video-ctrl-spacer" />
              {playback?.videoCodec ? <span className="video-codec-chip">{playback.videoCodec}</span> : null}
              <button
                type="button"
                className="video-ctrl"
                onClick={toggleFullscreen}
                aria-label={isFullscreen ? 'Exit full screen' : 'Full screen'}
                title={isFullscreen ? 'Exit full screen' : 'Full screen'}
              >
                {isFullscreen ? <Minimize2 size={16} /> : <Maximize2 size={16} />}
              </button>
            </div>
          </div>
        ) : null}
      </div>

      {notes.length > 0 ? (
        <p className="video-notes">
          {notes.map((note) => (
            <span key={note}>{note}</span>
          ))}
        </p>
      ) : null}
    </div>
  );
}
