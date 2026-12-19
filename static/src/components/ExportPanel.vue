<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from "vue";
import type { Copy } from "../i18n";
import NumberedTextarea from "./NumberedTextarea.vue";
import {
  copyText,
  downloadText,
  formatTracks,
  type Playlist,
  type ExportOptions,
} from "../lib/playlist";
import { downloadZip, sanitizeArchiveName } from "../lib/zip";
const props = defineProps<{
  t: Copy;
  list: Playlist | null;
  busy: boolean;
  options: ExportOptions;
}>();
const batchSize = ref(0);
const batchIndex = ref(0);
const text = ref("");
const notice = ref<
  "copied" | "copyFailed" | "downloaded" | "downloadedZip" | ""
>("");
let noticeTimer: number | undefined;
function setNotice(
  value: "copied" | "copyFailed" | "downloaded" | "downloadedZip" | "",
) {
  if (noticeTimer) {
    window.clearTimeout(noticeTimer);
    noticeTimer = undefined;
  }
  notice.value = value;
  if (value) {
    noticeTimer = window.setTimeout(() => {
      notice.value = "";
      noticeTimer = undefined;
    }, 2200);
  }
}
onUnmounted(() => {
  if (noticeTimer) {
    window.clearTimeout(noticeTimer);
  }
});
const songs = computed(() =>
  formatTracks(props.list?.tracks || [], props.options),
);
const batches = computed(() =>
  batchSize.value
    ? Math.max(1, Math.ceil(songs.value.length / batchSize.value))
    : 1,
);
const start = computed(() =>
  batchSize.value ? batchIndex.value * batchSize.value : 0,
);
const current = computed(() =>
  batchSize.value
    ? songs.value.slice(start.value, start.value + batchSize.value)
    : songs.value,
);
watch([songs, batchSize], () => {
  batchIndex.value = 0;
});
watch(
  current,
  (values) => {
    text.value = values.join("\n");
    setNotice("");
  },
  { immediate: true },
);
watch(text, () => {
  if (notice.value === "copied" || notice.value === "copyFailed") {
    return;
  }
  setNotice("");
});
async function copy() {
  try {
    await copyText(text.value);
    setNotice("copied");
  } catch {
    setNotice("copyFailed");
  }
}
function download() {
  downloadText(
    (props.list?.name || "GoMusic") +
      (batches.value > 1 ? `-${batchIndex.value + 1}` : ""),
    text.value,
  );
  setNotice("downloaded");
}
function downloadAllZip() {
  const baseName = sanitizeArchiveName(props.list?.name || "GoMusic");
  const totalBatches = batches.value;
  const pad = Math.max(2, String(totalBatches).length);
  const entries = Array.from({ length: totalBatches }, (_, index) => {
    const from = index * batchSize.value;
    const to = Math.min(songs.value.length, from + batchSize.value);
    const body =
      index === batchIndex.value
        ? text.value
        : songs.value.slice(from, to).join("\n");
    const part = String(index + 1).padStart(pad, "0");
    return {
      name: `${baseName}-${part}（${from + 1}-${to}）.txt`,
      content: "\ufeff" + body,
    };
  });
  downloadZip(baseName, entries);
  setNotice("downloadedZip");
}
</script>
<template>
  <section
    class="export-panel card result-card"
    :aria-busy="busy"
    aria-labelledby="export-heading"
  >
    <div class="result-header">
      <div class="result-title-group">
        <h2 v-if="list?.name" id="export-heading" class="playlist-name">
          {{ list.name }}
        </h2>
        <h2 v-else id="export-heading">{{ t.results }}</h2>
        <span v-if="list" class="count-pill"
          >{{ list.tracks.length }} {{ t.songs }}</span
        >
      </div>
      <div class="result-actions">
        <button
          type="button"
          class="primary-button copy-button"
          :class="{ 'is-copied': notice === 'copied' }"
          :disabled="!text.trim() || busy"
          @click="copy"
        >
          {{ notice === "copied" ? `✓ ${t.copied}` : t.copy }}
        </button>
        <button
          type="button"
          class="secondary-button"
          :disabled="!text.trim() || busy"
          @click="download"
        >
          {{ t.download }}
        </button>
        <button
          v-if="batches > 1"
          type="button"
          class="secondary-button"
          :disabled="!songs.length || busy"
          @click="downloadAllZip"
        >
          {{ t.downloadZip }}
        </button>
      </div>
    </div>
    <p v-if="list && !list.complete" class="partial-warning" role="status">
      <strong>{{ t.partial }}</strong> · {{ t.received }}
      {{ list.tracks.length }} / {{ t.total }} {{ list.total_count }}<br />{{
        list.source === "kugou" && list.preview
          ? t.kugouPreviewHint
          : t.partialHint
      }}
    </p>
    <details
      v-if="list && !list.complete && list.warnings.length"
      class="partial-details"
    >
      <summary>{{ t.warningDetails }}</summary>
      <ul>
        <li
          v-for="(warning, index) in list.warnings"
          :key="`${index}-${warning}`"
        >
          {{ warning }}
        </li>
      </ul>
    </details>
    <div
      v-if="songs.length > 500"
      class="batch-control"
      role="radiogroup"
      :aria-label="t.batch"
    >
      <div class="option-values segmented-control">
        <label
          ><input
            v-model.number="batchSize"
            type="radio"
            name="batch-size"
            :value="0"
          /><span>{{ t.all }}</span></label
        >
        <label
          ><input
            v-model.number="batchSize"
            type="radio"
            name="batch-size"
            :value="500"
          /><span>{{ t.batch500 }}</span></label
        >
      </div>
    </div>
    <NumberedTextarea
      v-model="text"
      :label="t.resultLabel"
      :placeholder="busy ? t.loading : t.resultPlaceholder"
      :disabled="!list || busy"
      :start="start + 1"
    />
    <p v-if="list && !list.tracks.length" class="empty-playlist">
      {{ t.emptyPlaylist }}
    </p>
    <div v-if="batches > 1" class="result-footer">
      <span class="range-indicator"
        >{{ start + 1 }}–{{ start + current.length }} / {{ songs.length }}
        {{ t.songs }}</span
      >
      <div class="batch-navigation">
        <button
          type="button"
          :disabled="batchIndex === 0"
          :aria-label="t.previous"
          @click="batchIndex--"
        >
          ←
        </button>
        <label class="batch-jump">
          <span>{{ t.batchLabel }}</span>
          <select
            v-model.number="batchIndex"
            class="batch-select"
            :aria-label="t.batchLabel"
          >
            <option v-for="n in batches" :key="n" :value="n - 1">
              {{ n }}
            </option>
          </select>
          <span>/ {{ batches }}</span>
        </label>
        <button
          type="button"
          :disabled="batchIndex + 1 >= batches"
          :aria-label="t.next"
          @click="batchIndex++"
        >
          →
        </button>
      </div>
    </div>
    <Transition name="toast">
      <div
        v-if="notice"
        class="action-toast"
        :class="{ 'is-error': notice === 'copyFailed' }"
        role="status"
      >
        {{ notice === "copyFailed" ? t[notice] : `✓ ${t[notice]}` }}
      </div>
    </Transition>
  </section>
</template>
