<template>
  <section class="search-history" data-status-history :data-history-scope="scope" :aria-labelledby="titleId" @keydown.esc.stop.prevent="closeZoom">
    <div class="search-history__header">
      <h3 :id="titleId">最近 24 小时</h3>
      <span>{{ scope === 'admin' ? '全站 API' : '搜题接口' }} · 每格 5 分钟 · 悬停放大查看 · Asia/Shanghai</span>
    </div>
    <div class="search-history__anchor" @pointerleave="leaveHover" @pointercancel="leaveHover">
      <div
        ref="band"
        class="search-history__band"
        :class="{ 'is-inspecting': opened }"
        data-search-history-band data-status-history-band
        role="slider"
        tabindex="0"
        aria-label="最近24小时请求状态，悬停或使用左右方向键放大查看时间段"
        aria-orientation="horizontal"
        :aria-valuemin="0"
        :aria-valuemax="lastIndex"
        :aria-valuenow="selected"
        :aria-valuetext="active.detail"
        :aria-controls="zoomId"
        @focus="openOnFocus"
        @keydown="moveSelection"
        @pointerenter="inspectPointer"
        @pointermove="inspectPointer"
        @click="openAtPosition"
      >
        <span
          v-for="(bucket, index) in view.buckets"
          :key="index"
          class="search-history__cell"
          data-search-history-cell data-status-history-cell
          :data-history-tier="bucket.tier"
          :style="{ backgroundColor: bucket.color }"
          aria-hidden="true"
        ></span>
        <span
          v-if="opened"
          class="search-history__cursor"
          data-history-cursor
          :style="{ left: `${activeBandPercent}%` }"
          aria-hidden="true"
        ></span>
      </div>
      <section
        v-show="opened"
        :id="zoomId"
        ref="zoom"
        class="search-history__zoom"
        :data-history-zoom="opened ? '' : null"
        :aria-labelledby="zoomTitleId"
        :data-placement="placement"
        :style="zoomStyle"
        @focusin="keepForKeyboard"
      >
        <span class="search-history__caret" :style="{ left: `${caretPercent}%` }" aria-hidden="true"></span>
        <div ref="zoomSurface" class="search-history__zoom-surface">
          <div class="search-history__loupe" data-history-loupe>
            <div class="search-history__loupe-top">
              <h4 :id="zoomTitleId">放大镜</h4>
              <span class="search-history__loupe-window">{{ active.label }}</span>
              <button type="button" class="search-history__close" data-history-close @click="closeZoom">关闭</button>
            </div>
            <div class="search-history__lens" aria-hidden="true">
              <span
                v-for="{ bucket, index } in loupeCells"
                :key="index"
                class="search-history__lens-cell"
                :class="{ 'is-active': selected === index }"
                :style="{ backgroundColor: bucket.color }"
              ></span>
              <span class="search-history__reticle-h"></span>
              <span class="search-history__reticle-v" :style="{ left: `${lensFocusPercent}%` }"></span>
              <span
                class="search-history__reticle-box"
                :style="{ left: `${lensFocusPercent}%`, width: `${100 / loupeCells.length}%` }"
              ></span>
            </div>
            <div class="search-history__readout" data-history-readout>
              <span class="search-history__swatch" :style="{ backgroundColor: active.color }" aria-hidden="true"></span>
              <div class="search-history__readout-main">
                <div class="search-history__readout-line">
                  <strong class="search-history__status-label">{{ activeSummary.statusLabel }}</strong>
                  <span class="search-history__rate-badge">{{ activeSummary.rateBadge }}</span>
                </div>
                <div class="search-history__readout-sub">{{ activeSummary.subline }}</div>
              </div>
            </div>
          </div>

          <p v-if="!view.available" class="search-history__hint">{{ view.hint }}</p>
          <template v-else>
            <div class="search-history__zoom-meta">
              <span class="search-history__hint">放大刻度：{{ zoomCells[0].bucket.label.split(' – ')[0] }} 至 {{ zoomCells.at(-1).bucket.label.split(' – ').at(-1) }}</span>
              <div class="search-history__nav">
                <button type="button" class="search-history__action" data-history-prev :disabled="selected === 0" @click="shift(-1)">上一个 5 分钟</button>
                <button type="button" class="search-history__action" data-history-next :disabled="selected === lastIndex" @click="shift(1)">下一个 5 分钟</button>
              </div>
            </div>
            <div class="search-history__zoom-grid" aria-label="放大后的五分钟区间">
              <button
                v-for="{ bucket, index } in zoomCells"
                :key="index"
                type="button"
                class="search-history__zoom-cell"
                :data-history-zoom-index="index"
                :aria-pressed="selected === index"
                :aria-label="bucket.detail"
                @click="selected = index"
              >
                <i :style="{ backgroundColor: bucket.color }" aria-hidden="true"></i>
                {{ bucket.label.split(' – ')[0].split(' ').at(-1) }}
              </button>
            </div>
            <p class="search-history__detail">{{ active.detail }}</p>
            <ol class="search-history__minutes">
              <li v-for="row in active.minutes" :key="row.minute" :data-history-minute="row.minute">
                <strong>{{ row.time }}</strong> · {{ row.status }}
                <template v-if="row.request">
                  · {{ count(row.request.totalRequests) }} 次请求（成功 {{ count(row.request.successRequests) }}）
                  <span v-if="row.request.totalRequests"> · 平均延迟 {{ count(row.request.avgLatencyMs) }} ms</span>
                  <p v-if="scope === 'admin'">失败 {{ count(row.request.failedRequests) }} · 上游失败 {{ count(row.request.upstreamFailures) }} · 超时失败 {{ count(row.request.timeoutFailures) }} · 认证失败 {{ count(row.request.authFailures) }} · 额度失败 {{ count(row.request.quotaFailures) }}</p>
                </template>
                <template v-if="scope === 'admin'">
                  <p v-if="row.process">
                    进程采样 {{ row.process.sampledAt }} · Goroutine {{ count(row.process.goroutines) }} · 运行 {{ count(row.process.uptimeSeconds) }} 秒 ·
                    堆分配 {{ bytes(row.process.memory.heapAllocBytes) }} · 堆系统 {{ bytes(row.process.memory.heapSysBytes) }} ·
                    系统内存 {{ bytes(row.process.memory.sysBytes) }} · 栈占用 {{ bytes(row.process.memory.stackInuseBytes) }} · GC {{ count(row.process.memory.gcCycles) }}
                  </p>
                  <p v-else>暂无进程采样</p>
                </template>
              </li>
            </ol>
          </template>
        </div>
      </section>
    </div>
    <div v-if="view.axis.length" class="search-history__axis">
      <span v-for="label in view.axis" :key="label">{{ label }}</span>
    </div>
    <p v-if="scope === 'admin'" class="search-history__detail" data-search-history-detail data-status-history-active aria-live="polite">{{ active.detail }}</p>
    <button
      v-if="scope === 'admin'"
      ref="toggle"
      class="search-history__action"
      type="button"
      data-history-zoom-toggle
      :aria-expanded="opened"
      :aria-controls="zoomId"
      @click="toggleZoom"
    >{{ opened ? '收起放大历史' : '查看放大历史' }}</button>

    <p class="search-history__updated" data-search-history-updated>服务端时窗截至 {{ view.updatedText }}</p>
    <div class="search-history__legend" aria-label="色带图例">
      <span><i class="search-history__unknown"></i>暂无采样</span>
      <span><i class="search-history__empty"></i>已采样无请求</span>
      <span><i class="search-history__scale"></i>成功率 0% → 100%</span>
    </div>
    <p class="search-history__hint" data-search-history-hint>{{ view.hint }}</p>
    <p v-if="view.restartText" class="search-history__hint" data-history-restart>{{ view.restartText }}</p>
  </section>
</template>

<script>
import { computed, nextTick, ref, useId, watch } from 'vue'
import { buildStatusHistory, formatStatusBytes, formatStatusCount, SEARCH_HISTORY_BUCKET_COUNT } from '@/utils/searchStatusHistory.mjs'

const ZOOM_GROUP = 12
const LOUPE_WINDOW = 9
const ZOOM_SPACING = 18 // caret + pointer bridge + viewport inset
const ZOOM_HEIGHT_LIMIT = 460
const LOUPE_WIDTH_SEARCH = 430
const LOUPE_WIDTH_ADMIN = 540

export default {
  name: 'SearchStatusHistory',
  props: {
    payload: { type: Object, default: null },
    scope: { type: String, default: 'search', validator: value => ['search', 'admin'].includes(value) },
  },
  setup(props) {
    const id = 'status-history-' + useId()
    const lastIndex = SEARCH_HISTORY_BUCKET_COUNT - 1
    const selected = ref(lastIndex)
    const hovered = ref(false)
    const explicit = ref(false)
    const opened = computed(() => hovered.value || explicit.value)
    let hoverDismissed = false
    let restoringFocus = false
    const band = ref(null)
    const toggle = ref(null)
    const zoom = ref(null)
    const zoomSurface = ref(null)
    const placement = ref('above')
    const zoomRoom = ref(null)
    const zoomLeftPx = ref(null)
    const zoomWidthPx = ref(null)
    const caretPercent = ref(50)
    const view = computed(() => buildStatusHistory(props.payload, props.scope))
    const active = computed(() => view.value.buckets[selected.value])
    const activeBandPercent = computed(() => ((selected.value + 0.5) / SEARCH_HISTORY_BUCKET_COUNT) * 100)
    const zoomCells = computed(() => {
      const first = Math.max(0, Math.min(SEARCH_HISTORY_BUCKET_COUNT - ZOOM_GROUP, selected.value - Math.floor(ZOOM_GROUP / 2)))
      return view.value.buckets.slice(first, first + ZOOM_GROUP).map((bucket, offset) => ({ bucket, index: first + offset }))
    })
    const loupeCells = computed(() => {
      const half = Math.floor(LOUPE_WINDOW / 2)
      const first = Math.max(0, Math.min(SEARCH_HISTORY_BUCKET_COUNT - LOUPE_WINDOW, selected.value - half))
      return view.value.buckets.slice(first, first + LOUPE_WINDOW).map((bucket, offset) => ({ bucket, index: first + offset }))
    })
    const lensFocusPercent = computed(() => {
      const offset = loupeCells.value.findIndex(item => item.index === selected.value)
      const idx = offset >= 0 ? offset : Math.floor(loupeCells.value.length / 2)
      return ((idx + 0.5) / loupeCells.value.length) * 100
    })
    const activeSummary = computed(() => {
      const bucket = active.value
      if (!view.value.available) {
        return { statusLabel: '历史暂不可用', rateBadge: '—', subline: '服务端未提供可确认时窗' }
      }
      const minutes = bucket.minutes || []
      const observed = minutes.filter(row => row.request)
      const total = observed.reduce((sum, row) => sum + row.request.totalRequests, 0)
      const success = observed.reduce((sum, row) => sum + row.request.successRequests, 0)
      if (!observed.length) {
        return { statusLabel: '暂无采样', rateBadge: '0/5 分', subline: `${bucket.label} · 暂无分钟采样` }
      }
      if (!total) {
        return { statusLabel: '已采样无请求', rateBadge: '0 次', subline: `${bucket.label} · 覆盖 ${observed.length}/5 分钟` }
      }
      const rate = success / total
      const pct = rate === 1 ? '100%' : rate === 0 ? '0%' : `${Number((rate * 100).toFixed(1))}%`
      const label = rate === 1 ? '全部成功' : rate === 0 ? '全部失败' : '部分失败'
      const weightedLatency = observed.reduce((sum, row) => sum + row.request.avgLatencyMs * row.request.totalRequests, 0)
      const avgLatency = Math.round(weightedLatency / total)
      return {
        statusLabel: label,
        rateBadge: pct,
        subline: `${formatStatusCount(success)}/${formatStatusCount(total)} 成功 · 均延迟 ${formatStatusCount(avgLatency)} ms · 覆盖 ${observed.length}/5 分`,
      }
    })
    const zoomStyle = computed(() => {
      const style = { '--history-zoom-room': zoomRoom.value }
      if (zoomLeftPx.value !== null && zoomWidthPx.value !== null) {
        style.left = `${zoomLeftPx.value}px`
        style.width = `${zoomWidthPx.value}px`
        style.right = 'auto'
      }
      return style
    })
    const shift = delta => { selected.value = Math.max(0, Math.min(lastIndex, selected.value + delta)) }
    const openExplicitly = () => { explicit.value = true }
    const openOnFocus = () => { if (!restoringFocus) openExplicitly() }
    const closeZoom = () => {
      if (!opened.value) return
      const returnFocus = zoom.value?.contains(zoom.value.ownerDocument.activeElement)
      hoverDismissed ||= hovered.value
      hovered.value = false
      explicit.value = false
      if (returnFocus) void nextTick(() => {
        restoringFocus = true
        const focusTarget = toggle.value || band.value
        focusTarget?.focus({ preventScroll: true })
        restoringFocus = false
      })
    }
    const toggleZoom = () => {
      if (opened.value) closeZoom()
      else {
        openExplicitly()
        void nextTick(() => zoom.value?.querySelector('[data-history-close]')?.focus({ preventScroll: true }))
      }
    }
    const keepForKeyboard = event => {
      if (event.target.matches(':focus-visible')) openExplicitly()
    }
    const moveSelection = event => {
      const deltas = { ArrowLeft: -1, ArrowDown: -1, ArrowRight: 1, ArrowUp: 1 }
      if (event.key === 'Home') selected.value = 0
      else if (event.key === 'End') selected.value = lastIndex
      else if (Object.hasOwn(deltas, event.key)) shift(deltas[event.key])
      else if (event.key !== 'Enter' && event.key !== ' ') return
      openExplicitly()
      event.preventDefault()
    }
    const selectPosition = event => {
      const rect = event.currentTarget.getBoundingClientRect()
      if (!rect.width || !Number.isFinite(event.clientX)) return
      const index = Math.floor((event.clientX - rect.left) / rect.width * SEARCH_HISTORY_BUCKET_COUNT)
      selected.value = Math.max(0, Math.min(lastIndex, index))
    }
    const inspectPointer = event => {
      if (event.pointerType !== 'mouse' || hoverDismissed) return
      selectPosition(event)
      hovered.value = true
    }
    const leaveHover = event => {
      if (event.pointerType !== 'mouse') return
      hovered.value = false
      hoverDismissed = false
    }
    const openAtPosition = event => {
      selectPosition(event)
      openExplicitly()
    }
    const placeZoom = () => {
      const owner = band.value?.ownerDocument.defaultView
      const rect = band.value?.getBoundingClientRect()
      if (!owner || !rect?.width || !zoomSurface.value) return
      const above = rect.top - ZOOM_SPACING
      const below = owner.innerHeight - rect.bottom - ZOOM_SPACING
      const scrollHeight = zoomSurface.value.scrollHeight
      const desired = scrollHeight ? Math.min(ZOOM_HEIGHT_LIMIT, scrollHeight + 2) : ZOOM_HEIGHT_LIMIT
      // Prefer opening above the band like a loupe popover whenever there is enough room.
      placement.value = (above >= desired || above >= below) ? 'above' : 'below'
      const room = placement.value === 'above' ? above : below
      zoomRoom.value = `${Math.max(0, Math.floor(room))}px`

      const targetWidth = props.scope === 'admin' ? LOUPE_WIDTH_ADMIN : LOUPE_WIDTH_SEARCH
      const width = Math.min(rect.width, targetWidth)
      const anchorX = ((selected.value + 0.5) / SEARCH_HISTORY_BUCKET_COUNT) * rect.width
      const left = Math.max(0, Math.min(rect.width - width, anchorX - width / 2))
      zoomWidthPx.value = Math.round(width)
      zoomLeftPx.value = Math.round(left)
      const caretOffset = width > 0 ? ((anchorX - left) / width) * 100 : 50
      caretPercent.value = Math.max(6, Math.min(94, Number(caretOffset.toFixed(2))))
    }
    watch(selected, () => {
      if (opened.value) placeZoom()
    })
    watch(opened, (visible, _, onCleanup) => {
      const owner = band.value?.ownerDocument.defaultView
      if (!visible || !owner) return
      const dismissOnEscape = event => {
        if (event.key === 'Escape' && !event.defaultPrevented) closeZoom()
      }
      placeZoom()
      let listening = true
      void nextTick(() => { if (listening) placeZoom() })
      owner.addEventListener('resize', placeZoom)
      owner.addEventListener('scroll', placeZoom, { capture: true, passive: true })
      owner.document.addEventListener('keydown', dismissOnEscape)
      onCleanup(() => {
        listening = false
        owner.removeEventListener('resize', placeZoom)
        owner.removeEventListener('scroll', placeZoom, true)
        owner.document.removeEventListener('keydown', dismissOnEscape)
      })
    }, { flush: 'post' })
    return {
      titleId: id, zoomId: id + '-zoom', zoomTitleId: id + '-zoom-title',
      view, active, selected, lastIndex, zoomCells, loupeCells, activeBandPercent, lensFocusPercent, activeSummary,
      opened, band, toggle, zoom, zoomSurface, placement, zoomRoom, zoomStyle, caretPercent, shift,
      openOnFocus, toggleZoom, keepForKeyboard, moveSelection, inspectPointer, leaveHover, openAtPosition, closeZoom,
      count: formatStatusCount, bytes: formatStatusBytes,
    }
  },
}
</script>

<style scoped>
.search-history { min-width: 0; margin-top: 24px; padding-top: 20px; border-top: 1px solid var(--console-border); }
.search-history__header { display: flex; align-items: baseline; justify-content: space-between; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.search-history__header h3, .search-history__header h4 { margin: 0; color: var(--console-text); font-size: 15px; font-weight: 600; }
.search-history__header > span, .search-history__axis { color: var(--console-muted); font-size: 12px; }
.search-history__anchor { position: relative; }
.search-history__band {
  position: relative;
  display: flex;
  width: 100%;
  height: 28px;
  overflow: hidden;
  border-radius: 8px;
  cursor: crosshair;
  background: #94a3b8;
  box-shadow: inset 0 0 0 1px rgb(15 23 42 / 12%);
  transition: box-shadow 0.16s ease;
}
.search-history__band.is-inspecting { box-shadow: inset 0 0 0 1px rgb(15 23 42 / 22%), 0 0 0 2px color-mix(in srgb, var(--console-primary, #1677ff) 25%, transparent); }
.search-history :is(button, [role='slider']):focus-visible { outline: 2px solid var(--console-primary, #1677ff); outline-offset: 2px; }
.search-history__cell { flex: 1 1 0; min-width: 0; height: 100%; }
.search-history__cursor {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 3px;
  transform: translateX(-50%);
  background: #ffffff;
  box-shadow: 0 0 0 1px rgb(15 23 42 / 70%), 0 0 6px rgb(15 23 42 / 45%);
  pointer-events: none;
  z-index: 2;
}
.search-history__axis { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); text-align: center; gap: 2px; margin-top: 8px; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.search-history__axis span:first-child { text-align: left; }
.search-history__axis span:last-child { text-align: right; }
.search-history__detail { margin: 10px 0 8px; color: var(--console-text); font-size: 12px; line-height: 1.65; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.search-history__updated { margin: 12px 0 8px; color: var(--console-muted); font-size: 12px; font-variant-numeric: tabular-nums; }
.search-history__legend { display: flex; flex-wrap: wrap; gap: 8px 16px; color: var(--console-muted); font-size: 12px; }
.search-history__legend > span { display: inline-flex; align-items: center; gap: 6px; }
.search-history__legend i { display: inline-block; width: 14px; height: 8px; border-radius: 2px; }
.search-history__legend .search-history__unknown { background: #94a3b8; }
.search-history__legend .search-history__empty { background: #d1d5db; }
.search-history__legend .search-history__scale { width: 64px; background: linear-gradient(90deg, #7f1d1d, #dc2626, #f97316, #eab308, #22c55e, #15803d); }
.search-history__hint { margin: 8px 0 0; color: var(--console-muted); font-size: 12px; line-height: 1.65; }

.search-history__zoom {
  --history-zoom-gap: 12px;
  position: absolute;
  z-index: 24;
  inset-inline: 0;
  inset-block-start: calc(100% + var(--history-zoom-gap));
}
.search-history__zoom[data-placement='above'] {
  inset-block-start: auto;
  inset-block-end: calc(100% + var(--history-zoom-gap));
}
/* Invisible hover bridge so moving the cursor from band into the floating loupe never dismisses it. */
.search-history__zoom::before {
  content: '';
  position: absolute;
  inset-inline: 0;
  inset-block-end: 100%;
  block-size: var(--history-zoom-gap);
}
.search-history__zoom[data-placement='above']::before {
  inset-block-end: auto;
  inset-block-start: 100%;
}
.search-history__caret {
  position: absolute;
  top: -6px;
  width: 12px;
  height: 12px;
  transform: translateX(-50%) rotate(45deg);
  background: var(--console-surface, #ffffff);
  border-top: 1px solid var(--console-border, #d1d5db);
  border-left: 1px solid var(--console-border, #d1d5db);
  pointer-events: none;
  z-index: 2;
}
.search-history__zoom[data-placement='above'] .search-history__caret {
  top: auto;
  bottom: -6px;
  border-top: 0;
  border-left: 0;
  border-right: 1px solid var(--console-border, #d1d5db);
  border-bottom: 1px solid var(--console-border, #d1d5db);
}
.search-history__zoom-surface {
  position: relative;
  z-index: 1;
  box-sizing: border-box;
  max-block-size: min(29rem, var(--history-zoom-room, 62vh));
  overflow: auto;
  overscroll-behavior: contain;
  padding: 12px 14px 14px;
  border: 1px solid var(--console-border, #d1d5db);
  border-radius: 14px;
  color: var(--console-text);
  background: var(--console-surface, Canvas);
  box-shadow: var(--shadow-2, 0 16px 40px rgb(0 0 0 / 22%));
}

.search-history__loupe {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--console-border, #d1d5db);
}
.search-history__loupe-top {
  display: flex;
  align-items: center;
  gap: 8px;
}
.search-history__loupe-top h4 {
  margin: 0;
  font-size: 13px;
  font-weight: 650;
  color: var(--console-text);
}
.search-history__loupe-window {
  margin-inline-end: auto;
  font-size: 12px;
  color: var(--console-muted);
  font-variant-numeric: tabular-nums;
}
.search-history__close {
  border: 1px solid var(--console-border, #d1d5db);
  background: var(--console-surface-muted, transparent);
  color: var(--console-muted);
  border-radius: 6px;
  padding: 2px 8px;
  min-height: 26px;
  font-size: 12px;
  cursor: pointer;
}
.search-history__close:hover {
  color: var(--console-text);
  border-color: var(--console-primary, #1677ff);
}
.search-history__lens {
  position: relative;
  display: flex;
  width: 100%;
  height: 68px;
  border-radius: 10px;
  overflow: hidden;
  border: 1px solid rgb(15 23 42 / 18%);
  background: #0f172a;
  box-shadow: inset 0 1px 4px rgb(0 0 0 / 18%);
}
.search-history__lens-cell {
  flex: 1 1 0;
  min-width: 0;
  height: 100%;
  transition: filter 0.12s ease;
}
.search-history__lens-cell:not(.is-active) {
  filter: brightness(0.92);
}
.search-history__reticle-h {
  position: absolute;
  left: 0;
  right: 0;
  top: 50%;
  height: 1px;
  background: rgb(15 23 42 / 48%);
  box-shadow: 0 1px 0 rgb(255 255 255 / 35%);
  pointer-events: none;
}
.search-history__reticle-v {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 1px;
  transform: translateX(-50%);
  background: rgb(15 23 42 / 55%);
  box-shadow: 1px 0 0 rgb(255 255 255 / 38%);
  pointer-events: none;
}
.search-history__reticle-box {
  position: absolute;
  top: 4px;
  bottom: 4px;
  transform: translateX(-50%);
  border: 2px solid #ffffff;
  border-radius: 5px;
  box-shadow: 0 0 0 1px rgb(15 23 42 / 65%), inset 0 0 0 1px rgb(15 23 42 / 45%);
  pointer-events: none;
}
.search-history__readout {
  display: flex;
  align-items: center;
  gap: 12px;
}
.search-history__swatch {
  flex-shrink: 0;
  width: 34px;
  height: 34px;
  border-radius: 8px;
  border: 1px solid rgb(15 23 42 / 18%);
  box-shadow: inset 0 1px 2px rgb(255 255 255 / 22%);
}
.search-history__readout-main {
  min-width: 0;
  flex: 1;
}
.search-history__readout-line {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.search-history__status-label {
  font-size: 14px;
  font-weight: 700;
  color: var(--console-text);
  line-height: 1.3;
}
.search-history__rate-badge {
  display: inline-flex;
  align-items: center;
  padding: 1px 8px;
  border-radius: 6px;
  font-size: 12px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  background: var(--console-selected, #eef2ff);
  color: var(--console-text);
  border: 1px solid var(--console-border, #d1d5db);
}
.search-history__readout-sub {
  margin-top: 2px;
  font-size: 12px;
  color: var(--console-muted);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

.search-history__zoom-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 10px;
  margin-top: 10px;
}
.search-history__zoom-meta .search-history__hint {
  margin: 0;
}
.search-history__zoom-grid { display: grid; grid-template-columns: repeat(12, minmax(0, 1fr)); gap: 3px; margin-top: 8px; }
.search-history__action, .search-history__zoom-cell { border: 1px solid var(--console-border, #d1d5db); background: var(--console-surface, transparent); color: var(--console-text, inherit); border-radius: 6px; min-height: 32px; cursor: pointer; }
.search-history__action { padding: 3px 9px; font-size: 12px; }
.search-history__action:disabled { cursor: not-allowed; opacity: .5; }
.search-history__zoom-cell { min-width: 0; padding: 3px 1px; font-size: 10px; font-variant-numeric: tabular-nums; }
.search-history__zoom-cell[aria-pressed='true'] { border-color: var(--console-primary, #1677ff); background: var(--console-selected); font-weight: 700; }
.search-history__zoom-cell i { display: block; width: 88%; height: 8px; margin: 0 auto 3px; border-radius: 2px; }
.search-history__nav { display: flex; flex-wrap: wrap; gap: 6px; }
.search-history__minutes { margin: 0; padding: 0; list-style: none; font-size: 12px; line-height: 1.6; overflow-wrap: anywhere; }
.search-history__minutes li + li { border-top: 1px solid var(--console-border, #d1d5db); }
.search-history__minutes li { padding: 5px 0; }
.search-history__minutes p { margin: 3px 0 0; color: var(--console-muted); }
@media (max-width: 760px) {
  .search-history__zoom-grid { grid-template-columns: repeat(6, minmax(0, 1fr)); }
  .search-history__action, .search-history__zoom-cell { min-height: 40px; }
}
</style>
