<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { messages } from "./i18n";
import { usePlaylist } from "./composables/usePlaylist";
import {
  kugouCodeOf,
  playlistSources,
  type ExportOptions,
} from "./lib/playlist";
import PlaylistForm from "./components/PlaylistForm.vue";
import ExportPanel from "./components/ExportPanel.vue";
import TransferGuide from "./components/TransferGuide.vue";
function preference(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
const language = ref<"zh" | "en">(
  preference("gomusic-language") === "en" ? "en" : "zh",
);
const exportOptions = reactive<ExportOptions>({
  detailed: false,
  format: "song-singer",
  order: "normal",
});
const showStars = ref(true);
const starsLoaded = ref(false);
const t = computed(() => messages[language.value]);
const destinationParts = computed(() => {
  const raw = t.value.destinations;
  const match = raw.match(/^(迁移至|Transfer to)\s+(.+)$/);
  const prefix = match?.[1] ?? "";
  const list = (match?.[2] ?? raw)
    .split(/\s*\/\s*/)
    .map((item) => item.trim())
    .filter(Boolean);
  return { prefix, list };
});
watch(
  language,
  (value) => {
    document.documentElement.lang = value === "zh" ? "zh-CN" : "en";
    try {
      localStorage.setItem("gomusic-language", value);
    } catch {
      /* Optional preference. */
    }
  },
  { immediate: true },
);
const { link, playlist, loading, error, load, cancel } = usePlaylist();
const errorMessage = computed(() => {
  if (!error.value) return "";
  if (error.value.kind === "invalid" && kugouCodeOf(link.value))
    return t.value.errorKugouCode;
  const keys = {
    invalid: "errorInvalid",
    network: "errorNetwork",
    timeout: "errorTimeout",
    server: "errorServer",
    response: "errorResponse",
  } as const;
  return t.value[keys[error.value.kind]];
});
</script>
<template>
  <div class="site-shell">
    <header class="site-header">
      <a class="brand" href="/" aria-label="GoMusic">GoMusic</a>
      <nav aria-label="GoMusic">
        <a
          class="github-link"
          href="https://github.com/Bistutu/GoMusic"
          target="_blank"
          rel="noopener noreferrer"
          ><img
            v-if="showStars"
            v-show="starsLoaded"
            class="github-stars"
            src="https://img.shields.io/github/stars/Bistutu/GoMusic?style=flat-square&logo=github&label=Star"
            alt="GitHub stars"
            height="20"
            @load="starsLoaded = true"
            @error="showStars = false"
          /><span v-if="!starsLoaded || !showStars">GitHub</span></a
        >
        <button
          type="button"
          class="language-button"
          :aria-label="t.language"
          :title="t.language"
          @click="language = language === 'zh' ? 'en' : 'zh'"
        >
          <svg
            aria-hidden="true"
            focusable="false"
            viewBox="0 0 24 24"
            width="16"
            height="16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
          >
            <circle cx="12" cy="12" r="9" />
            <ellipse cx="12" cy="12" rx="4" ry="9" />
            <path d="M3 12h18" />
          </svg>
          {{ language === "zh" ? "English" : "中文" }}
        </button>
      </nav>
    </header>
    <main>
      <div class="page-intro">
        <h1>{{ t.title }}</h1>
        <div class="source-summary">
          <ul class="source-list" role="list" :aria-label="t.sources">
            <li v-for="(source, index) in playlistSources" :key="source">
              <span v-if="index === 0" class="source-prefix" aria-hidden="true">
                {{ t.from }}
              </span>
              <span class="source-name">{{ t[source] }}</span>
            </li>
          </ul>
          <ul
            class="source-list destination-list playlist-destinations"
            role="list"
            :aria-label="t.destinations"
          >
            <li v-for="(dest, index) in destinationParts.list" :key="dest">
              <span
                v-if="index === 0 && destinationParts.prefix"
                class="source-prefix"
                aria-hidden="true"
              >
                {{ destinationParts.prefix }}
              </span>
              <span class="source-name">{{ dest }}</span>
            </li>
          </ul>
        </div>
      </div>
      <PlaylistForm
        v-model="link"
        :t="t"
        :busy="loading"
        :error="errorMessage"
        :options="exportOptions"
        @submit="load"
        @cancel="cancel"
      />
      <ExportPanel
        :t="t"
        :list="playlist"
        :busy="loading"
        :options="exportOptions"
      />
      <TransferGuide :t="t" />
    </main>
  </div>
</template>
