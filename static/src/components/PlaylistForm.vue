<script setup lang="ts">
import { computed } from "vue";
import { platformOf, type ExportOptions } from "../lib/playlist";
import type { Copy } from "../i18n";
const link = defineModel<string>({ required: true });
const props = defineProps<{
  t: Copy;
  busy: boolean;
  error: string;
  options: ExportOptions;
}>();
const emit = defineEmits<{ submit: []; cancel: [] }>();
const exampleUrl = "http://163cn.tv/zoIxm3";
const platform = computed(() => {
  const source = platformOf(link.value);
  return source ? props.t[source] : "";
});
</script>
<template>
  <form class="playlist-form card input-card" @submit.prevent="emit('submit')">
    <div class="input-label-row">
      <div class="input-label-group">
        <label class="input-label" for="playlist-link">{{
          t.inputLabel
        }}</label>
        <span v-if="platform" class="detected-badge">{{
          t.detected + platform
        }}</span>
      </div>
      <button
        type="button"
        class="text-button example-link"
        :disabled="busy"
        :title="exampleUrl"
        @click="link = exampleUrl"
      >
        <svg
          width="13"
          height="13"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path
            d="M12 3l1.9 5.8a2 2 0 0 0 1.3 1.3L21 12l-5.8 1.9a2 2 0 0 0-1.3 1.3L12 21l-1.9-5.8a2 2 0 0 0-1.3-1.3L3 12l5.8-1.9a2 2 0 0 0 1.3-1.3L12 3z"
          />
        </svg>
        <span>{{ t.example }}</span>
      </button>
    </div>
    <textarea
      id="playlist-link"
      v-model="link"
      class="link-input"
      rows="2"
      :placeholder="t.inputPlaceholder"
      :disabled="busy"
      :aria-invalid="Boolean(error)"
      :aria-describedby="error ? 'input-error' : undefined"
      spellcheck="false"
      @keydown.enter.exact.prevent="emit('submit')"
      @keydown.ctrl.enter.prevent="emit('submit')"
      @keydown.meta.enter.prevent="emit('submit')"
    />
    <div class="playlist-options">
      <div class="option-row" role="radiogroup" :aria-label="t.format">
        <span class="option-label sr-only">{{ t.format }}</span>
        <div class="option-values segmented-control">
          <label
            ><input
              v-model="options.format"
              type="radio"
              value="song-singer"
              name="format"
            /><span>{{ t.songSinger }}</span></label
          ><label
            ><input
              v-model="options.format"
              type="radio"
              value="singer-song"
              name="format"
            /><span>{{ t.singerSong }}</span></label
          ><label
            ><input
              v-model="options.format"
              type="radio"
              value="song"
              name="format"
            /><span>{{ t.songOnly }}</span></label
          >
        </div>
      </div>
      <div class="option-row" role="radiogroup" :aria-label="t.order">
        <span class="option-label sr-only">{{ t.order }}</span>
        <div class="option-values segmented-control">
          <label
            ><input
              v-model="options.order"
              type="radio"
              value="normal"
              name="order"
            /><span>{{ t.normal }}</span></label
          ><label
            ><input
              v-model="options.order"
              type="radio"
              value="reverse"
              name="order"
            /><span>{{ t.reverse }}</span></label
          >
        </div>
      </div>
      <div class="original-option-wrap">
        <label class="original-option" :title="t.originalHint"
          ><input v-model="options.detailed" type="checkbox" /><span>{{
            t.original
          }}</span></label
        >
        <span
          class="hint-badge"
          tabindex="0"
          role="button"
          :aria-label="t.originalHint"
          >?<span class="hint-popover" role="tooltip">{{
            t.originalHint
          }}</span></span
        >
      </div>
    </div>
    <div class="fetch-actions">
      <div class="fetch-button-slot">
        <button class="primary-button" :disabled="busy" type="submit">
          <span v-if="busy" class="spinner" />{{ busy ? t.loading : t.fetch }}
        </button>
        <button
          v-if="busy"
          type="button"
          class="text-button cancel-button"
          @click="emit('cancel')"
        >
          {{ t.cancel }}
        </button>
      </div>
    </div>
    <p v-if="error" id="input-error" class="error-message" role="alert">
      {{ error }}
    </p>
  </form>
</template>
