"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import {
  CalendarDays,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Eye,
  ExternalLink,
  FilePlus2,
  Files,
  FolderOpen,
  Globe,
  ListChecks,
  LoaderCircle,
  LocateFixed,
  MessageCircle,
  Mic,
  PanelLeftClose,
  Search,
  Settings,
  Tag,
  Trash2,
} from "lucide-react";
import { PinnedDocumentTree } from "./pinned-document-tree";
import { publicationResponseJSON, type PublicationStatus } from "./publication-api";
import type { TreePlacement } from "./document-tree";
import { allTags, localDateKey } from "./markdown";
import type {
  DocumentLocation,
  NotebookRecord,
  WorkspaceView,
} from "./types";

export interface KnowledgeBaseCatalog {
  directory: string;
  active: string;
  knowledgeBases: {
    name: string;
    label: string;
    color: string;
    sizeBytes: number;
    modifiedAt: string;
  }[];
}

interface WorkspaceSidebarProps {
  notebook: NotebookRecord;
  notebooks: readonly NotebookRecord[];
  knowledgeBaseCatalog: KnowledgeBaseCatalog | null;
  knowledgeBaseSwitching: boolean;
  publishing: boolean;
  previewing: boolean;
  publishDisabled: boolean;
  publishDisabledReason: string;
  documents: readonly DocumentLocation[];
  view: WorkspaceView;
  onNavigate: (view: WorkspaceView) => void;
  onSearch: () => void;
  onNewNote: () => void;
  onPrevious: () => void;
  onNext: () => void;
  canGoPrevious: boolean;
  canGoNext: boolean;
  onCollapse: () => void;
  onNotebookChange: (notebookId: string) => void;
  onKnowledgeBaseChange: (knowledgeBaseName: string) => void;
  onKnowledgeBasePublication: (knowledgeBaseName: string) => void;
  onPublish: () => void;
  onPreview: () => void;
  onKnowledgeBaseColorChange: (color: string) => void;
  onKnowledgeBaseCreate: () => void;
  onKnowledgeBaseReveal: () => void;
  onAudioMemo: () => void;
  onMovePinned: (id: string, target: string | null, placement: TreePlacement) => void;
  onUnpin: (id: string) => void;
  treeDisabled: boolean;
}

const KNOWLEDGE_BASE_COLORS = [
  { label: "靛蓝", value: "#5b4cf0" },
  { label: "紫色", value: "#8b5cf6" },
  { label: "玫红", value: "#d946ef" },
  { label: "红色", value: "#ef4444" },
  { label: "橙色", value: "#f97316" },
  { label: "绿色", value: "#22c55e" },
  { label: "青色", value: "#14b8a6" },
  { label: "蓝色", value: "#3b82f6" },
] as const;

function isView(view: WorkspaceView, kind: WorkspaceView["kind"]): boolean {
  return view.kind === kind;
}

export function WorkspaceSidebar({
  notebook,
  notebooks,
  knowledgeBaseCatalog,
  knowledgeBaseSwitching,
  publishing,
  previewing,
  publishDisabled,
  publishDisabledReason,
  documents,
  view,
  onNavigate,
  onSearch,
  onNewNote,
  onPrevious,
  onNext,
  canGoPrevious,
  canGoNext,
  onCollapse,
  onNotebookChange,
  onKnowledgeBaseChange,
  onKnowledgeBasePublication,
  onPublish,
  onPreview,
  onKnowledgeBaseColorChange,
  onKnowledgeBaseCreate,
  onKnowledgeBaseReveal,
  onAudioMemo,
  onMovePinned,
  onUnpin,
  treeDisabled,
}: WorkspaceSidebarProps) {
  const [knowledgeBaseMenuOpen, setKnowledgeBaseMenuOpen] = useState(false);
  const [colorMenuOpen, setColorMenuOpen] = useState(false);
  const knowledgeBaseMenuRef = useRef<HTMLDivElement>(null);
  const [publicLink, setPublicLink] = useState<{ knowledgeBase: string; url: string } | null>(null);
  const [publicLinkOpen, setPublicLinkOpen] = useState(false);
  const publicLinkRef = useRef<HTMLDivElement>(null);
  const publicLinkTriggerRef = useRef<HTMLButtonElement>(null);
  const publicLinkAnchorRef = useRef<HTMLAnchorElement>(null);
  const publicLinkRequestRef = useRef<AbortController | null>(null);
  const publicLinkMenuId = useId();
  const activeKnowledgeBaseName = knowledgeBaseCatalog?.active;
  const publicURL = !knowledgeBaseSwitching && publicLink && publicLink.knowledgeBase === activeKnowledgeBaseName ? publicLink.url : "";
  const refreshPublicLink = useCallback(() => {
    if (!activeKnowledgeBaseName || knowledgeBaseSwitching) return;
    publicLinkRequestRef.current?.abort();
    const controller = new AbortController();
    publicLinkRequestRef.current = controller;
    fetch("/api/publication", { signal: controller.signal })
      .then(publicationResponseJSON<PublicationStatus>)
      .then((status) => {
        if (!controller.signal.aborted) setPublicLink({ knowledgeBase: activeKnowledgeBaseName, url: status.publicURL ?? "" });
      })
      .catch(() => {});
  }, [activeKnowledgeBaseName, knowledgeBaseSwitching]);
  useEffect(() => {
    refreshPublicLink();
    return () => publicLinkRequestRef.current?.abort();
  }, [refreshPublicLink]);
  useEffect(() => {
    if (!publicLinkOpen) return;
    const closeOnOutsideClick = (event: PointerEvent) => {
      if (!publicLinkRef.current?.contains(event.target as Node)) setPublicLinkOpen(false);
    };
    document.addEventListener("pointerdown", closeOnOutsideClick);
    return () => document.removeEventListener("pointerdown", closeOnOutsideClick);
  }, [publicLinkOpen]);
  const tags = allTags(documents).slice(0, 8);
  const activeKnowledgeBase = knowledgeBaseCatalog?.knowledgeBases.find(
    (knowledgeBase) => knowledgeBase.name === knowledgeBaseCatalog.active,
  );
  const activeKnowledgeBaseLabel = activeKnowledgeBase?.label ?? "我的知识库";
  const activeKnowledgeBaseColor = activeKnowledgeBase?.color ?? notebook.accent;

  useEffect(() => {
    if (!knowledgeBaseMenuOpen) return;
    const closeOnOutsideClick = (event: PointerEvent) => {
      if (!knowledgeBaseMenuRef.current?.contains(event.target as Node)) {
        setKnowledgeBaseMenuOpen(false);
        setColorMenuOpen(false);
      }
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setKnowledgeBaseMenuOpen(false);
        setColorMenuOpen(false);
      }
    };
    document.addEventListener("pointerdown", closeOnOutsideClick);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeOnOutsideClick);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [knowledgeBaseMenuOpen]);

  return (
    <aside className="reflect-sidebar">
      <div className="sidebar-topline">
        <button
          type="button"
          onClick={onCollapse}
          title="收起侧栏"
          aria-label="收起侧栏"
        >
          <PanelLeftClose size={17} />
        </button>
        <button
          type="button"
          className={`sidebar-publish-button ${publishing ? "publishing" : ""}`}
          onClick={onPublish}
          disabled={publishing || previewing || publishDisabled}
          title={publishing ? `正在发布${activeKnowledgeBaseLabel}…` : previewing ? "正在加载知识库预览，请稍候" : publishDisabled ? publishDisabledReason : `发布${activeKnowledgeBaseLabel}`}
          aria-label={publishing ? "正在发布知识库" : "发布当前知识库"}
          aria-busy={publishing}
        >
          {publishing ? <LoaderCircle className="sidebar-publish-spinner" size={17} /> : <Globe size={17} />}
        </button>
        <div
          ref={publicLinkRef}
          className="sidebar-preview-controls"
          onMouseEnter={() => { refreshPublicLink(); if (window.matchMedia("(hover: hover)").matches) setPublicLinkOpen(true); }}
          onMouseLeave={() => setPublicLinkOpen(false)}
          onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setPublicLinkOpen(false); }}
          onKeyDown={(event) => {
            if (event.key === "Escape") { event.stopPropagation(); setPublicLinkOpen(false); publicLinkTriggerRef.current?.focus(); }
            if (event.key === "ArrowDown" && publicURL) {
              event.preventDefault(); setPublicLinkOpen(true);
              requestAnimationFrame(() => publicLinkAnchorRef.current?.focus());
            }
          }}
        >
        <button
          type="button"
          className={`sidebar-preview-button ${previewing ? "previewing" : ""}`}
          onClick={onPreview}
          disabled={publishing || previewing || publishDisabled}
          title={previewing ? `正在加载${activeKnowledgeBaseLabel}预览…` : publishing ? "正在发布知识库，请稍候" : publishDisabled ? publishDisabledReason : `预览${activeKnowledgeBaseLabel}`}
          aria-label={previewing ? "正在加载知识库预览" : "预览当前知识库"}
          aria-busy={previewing}
        >
          {previewing ? <LoaderCircle className="sidebar-publish-spinner" size={17} /> : <Eye size={17} />}
        </button>
        {publicURL ? <>
          <button
            ref={publicLinkTriggerRef}
            type="button"
            className="sidebar-public-link-trigger"
            title="打开公网链接"
            aria-label="公网访问菜单"
            aria-expanded={publicLinkOpen}
            aria-controls={publicLinkMenuId}
            onFocus={refreshPublicLink}
            onClick={() => setPublicLinkOpen((open) => !open)}
          ><ChevronDown size={12} /></button>
          {publicLinkOpen ? <div id={publicLinkMenuId} className="sidebar-public-link-menu">
            <a ref={publicLinkAnchorRef} href={publicURL} title={publicURL} target="_blank" rel="noopener noreferrer" onClick={() => setPublicLinkOpen(false)}>
              <ExternalLink size={15} />
              <span><strong>打开公网链接</strong><small>{publicURL}</small></span>
            </a>
          </div> : null}
        </> : null}
        </div>
        <span className="sidebar-topline-spacer" />
        <button
          type="button"
          onClick={onPrevious}
          disabled={!canGoPrevious}
          title="后退"
          aria-label="后退"
        >
          <ChevronLeft size={17} />
        </button>
        <button
          type="button"
          onClick={onNext}
          disabled={!canGoNext}
          title="前进"
          aria-label="前进"
        >
          <ChevronRight size={17} />
        </button>
      </div>

      <button type="button" className="sidebar-search" onClick={onSearch}>
        <Search size={16} />
        <span>搜索</span>
        <kbd>⌘ K</kbd>
      </button>

      <nav className="sidebar-primary" aria-label="主要导航">
        <button
          type="button"
          className={isView(view, "daily") ? "active" : ""}
          onClick={() => onNavigate({ kind: "daily", date: localDateKey() })}
        >
          <CalendarDays size={18} />
          <span>每日笔记</span>
          <kbd>⌘ D</kbd>
        </button>
        <button type="button" onClick={onNewNote}>
          <FilePlus2 size={18} />
          <span>新建笔记</span>
          <kbd>⌘ N</kbd>
        </button>
        <button
          type="button"
          className={isView(view, "all-notes") ? "active" : ""}
          onClick={() => onNavigate({ kind: "all-notes" })}
        >
          <Files size={18} />
          <span>全部笔记</span>
        </button>
        <button
          type="button"
          className={isView(view, "tasks") ? "active" : ""}
          onClick={() => onNavigate({ kind: "tasks" })}
        >
          <ListChecks size={18} />
          <span>任务</span>
          <kbd>⌘ T</kbd>
        </button>
        <button
          type="button"
          className={isView(view, "chat") ? "active" : ""}
          onClick={() => onNavigate({ kind: "chat" })}
        >
          <MessageCircle size={18} />
          <span>AI Chat</span>
          <kbd>⌘ J</kbd>
        </button>
        <button type="button" onClick={onAudioMemo}>
          <Mic size={18} />
          <span>音频备忘</span>
        </button>
        <button
          type="button"
          className={isView(view, "trash") ? "active" : ""}
          onClick={() => onNavigate({ kind: "trash" })}
        >
          <Trash2 size={18} />
          <span>废纸篓</span>
        </button>
      </nav>

      <PinnedDocumentTree key={knowledgeBaseCatalog?.active + notebook.id} notebook={notebook} documents={documents} activeId={view.kind === "note" ? view.documentId : undefined} disabled={treeDisabled} onOpen={(documentId) => onNavigate({ kind: "note", documentId })} onUnpin={onUnpin} onMove={onMovePinned} />

      {tags.length > 0 ? (
        <section className="sidebar-section sidebar-tags">
          <h3>标签</h3>
          {tags.map((tag) => (
            <button
              type="button"
              key={tag}
              className={view.kind === "tag" && view.tag === tag ? "active" : ""}
              onClick={() => onNavigate({ kind: "tag", tag })}
            >
              <Tag size={14} />
              <span>{tag}</span>
            </button>
          ))}
        </section>
      ) : null}

      <div className="sidebar-footer">
        {notebooks.length > 1 ? (
          <select
            className="notebook-switcher"
            value={notebook.id}
            onChange={(event) => onNotebookChange(event.target.value)}
            aria-label="切换笔记空间"
          >
            {notebooks.map((candidate) => (
              <option value={candidate.id} key={candidate.id}>
                {candidate.title}
              </option>
            ))}
          </select>
        ) : null}
        <div className="knowledge-base-footer" ref={knowledgeBaseMenuRef}>
          <button
            type="button"
            className="knowledge-base-trigger"
            onClick={() => {
              setKnowledgeBaseMenuOpen((open) => !open);
              setColorMenuOpen(false);
            }}
            disabled={!knowledgeBaseCatalog || knowledgeBaseSwitching}
            title={
              knowledgeBaseCatalog
                ? `${activeKnowledgeBaseLabel} · ${knowledgeBaseCatalog.directory}`
                : "正在读取知识库"
            }
            aria-label={`切换知识库：${activeKnowledgeBaseLabel}`}
            aria-haspopup="menu"
            aria-expanded={knowledgeBaseMenuOpen}
          >
            <span
              className="graph-swatch"
              style={{ backgroundColor: activeKnowledgeBaseColor }}
            />
            <span>{activeKnowledgeBaseLabel}</span>
          </button>
          <button
            type="button"
            className={`sidebar-settings-button ${isView(view, "settings") ? "active" : ""}`}
            aria-label="打开用户设置"
            title="用户设置"
            onClick={() => {
              setKnowledgeBaseMenuOpen(false);
              setColorMenuOpen(false);
              onNavigate({ kind: "settings" });
            }}
          >
            <Settings size={17} />
          </button>

          {knowledgeBaseMenuOpen && knowledgeBaseCatalog ? (
            <div
              className="knowledge-base-menu"
              role="menu"
              aria-label="切换知识库"
            >
              <div className="knowledge-base-list">
                {knowledgeBaseCatalog.knowledgeBases.map((knowledgeBase) => {
                  const current =
                    knowledgeBase.name === knowledgeBaseCatalog.active;
                  return (
                    <div className="knowledge-base-menu-row" key={knowledgeBase.name}>
                      <button
                        type="button"
                        role="menuitemradio"
                        aria-checked={current}
                        disabled={knowledgeBaseSwitching}
                        onClick={() => {
                          setKnowledgeBaseMenuOpen(false);
                          if (!current) onKnowledgeBaseChange(knowledgeBase.name);
                        }}
                      >
                        <span
                          className="knowledge-base-menu-swatch"
                          style={{ backgroundColor: knowledgeBase.color }}
                        />
                        <span>{knowledgeBase.label}</span>
                        {current ? <Check size={15} /> : null}
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        className="knowledge-base-publication-button"
                        aria-label={`${knowledgeBase.label}的发布配置`}
                        title={current ? "发布配置" : "切换到此知识库并打开发布配置"}
                        disabled={knowledgeBaseSwitching}
                        onClick={() => {
                          setKnowledgeBaseMenuOpen(false);
                          setColorMenuOpen(false);
                          onKnowledgeBasePublication(knowledgeBase.name);
                        }}
                      >
                        <Globe size={14} />
                        <span>发布配置</span>
                      </button>
                    </div>
                  );
                })}
              </div>

              <div className="knowledge-base-menu-separator" />

              <div
                className="knowledge-base-color-control"
                onPointerEnter={() => setColorMenuOpen(true)}
                onPointerLeave={() => setColorMenuOpen(false)}
              >
                <button
                  type="button"
                  role="menuitem"
                  aria-haspopup="menu"
                  aria-expanded={colorMenuOpen}
                  onClick={() => setColorMenuOpen((open) => !open)}
                >
                  <span
                    className="knowledge-base-menu-swatch"
                    style={{ backgroundColor: activeKnowledgeBaseColor }}
                  />
                  <span>知识库颜色</span>
                  <ChevronRight size={16} />
                </button>
                {colorMenuOpen ? (
                  <div
                    className="knowledge-base-color-menu"
                    role="menu"
                    aria-label="知识库颜色"
                  >
                    {KNOWLEDGE_BASE_COLORS.map((color) => (
                      <button
                        type="button"
                        role="menuitemradio"
                        aria-checked={color.value === activeKnowledgeBaseColor}
                        key={color.value}
                        onClick={() => onKnowledgeBaseColorChange(color.value)}
                      >
                        <span
                          className="knowledge-base-menu-swatch"
                          style={{ backgroundColor: color.value }}
                        />
                        <span>{color.label}</span>
                        {color.value === activeKnowledgeBaseColor ? (
                          <Check size={15} />
                        ) : null}
                      </button>
                    ))}
                  </div>
                ) : null}
              </div>

              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setKnowledgeBaseMenuOpen(false);
                  onKnowledgeBaseReveal();
                }}
              >
                <LocateFixed size={16} />
                <span>在 Finder 中显示知识库</span>
              </button>
              <button
                type="button"
                role="menuitem"
                disabled={knowledgeBaseSwitching}
                onClick={() => {
                  setKnowledgeBaseMenuOpen(false);
                  onKnowledgeBaseCreate();
                }}
              >
                <FolderOpen size={16} />
                <span>新建知识库…</span>
              </button>
              <button
                type="button"
                role="menuitem"
                className={isView(view, "settings") ? "active" : ""}
                onClick={() => {
                  setKnowledgeBaseMenuOpen(false);
                  onNavigate({ kind: "settings" });
                }}
              >
                <Settings size={16} />
                <span>用户设置</span>
              </button>
            </div>
          ) : null}
        </div>
      </div>
    </aside>
  );
}
