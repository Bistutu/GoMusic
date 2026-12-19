<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";

const text = defineModel<string>({ required: true });
const props = withDefaults(
  defineProps<{
    label: string;
    placeholder: string;
    disabled: boolean;
    start?: number;
  }>(),
  { start: 1 },
);
const area = ref<HTMLTextAreaElement>();
const mirror = ref<HTMLElement>();
const showNumbers = computed(() => !props.disabled || text.value.length > 0);
const lines = computed(() =>
  showNumbers.value ? text.value.split(/\r\n?|\n/) : [],
);
const digits = computed(() =>
  Math.max(2, String(props.start + lines.value.length - 1).length),
);
let observer: ResizeObserver | undefined;
let layoutFrame = 0;
let scrollFrame = 0;

function applyScroll() {
  scrollFrame = 0;
  if (area.value && mirror.value)
    mirror.value.style.transform = `translate3d(0, ${-area.value.scrollTop}px, 0)`;
}
function syncScroll() {
  if (scrollFrame) return;
  scrollFrame = requestAnimationFrame(applyScroll);
}
function syncLayout() {
  layoutFrame = 0;
  if (!area.value || !mirror.value) return;
  const element = area.value;
  const style = getComputedStyle(element);
  // Match the native content width, including classic scrollbar space and
  // fractional gutter widths, so wrapped lines keep their real row heights.
  mirror.value.style.width = `${
    element.getBoundingClientRect().width +
    parseFloat(style.marginLeft) -
    (element.offsetWidth - element.clientWidth)
  }px`;
  applyScroll();
}
function queueLayout() {
  if (layoutFrame) cancelAnimationFrame(layoutFrame);
  layoutFrame = requestAnimationFrame(syncLayout);
}
watch([text, () => props.start, () => props.disabled], queueLayout, {
  flush: "post",
});
onMounted(() => {
  if (typeof ResizeObserver !== "undefined") {
    observer = new ResizeObserver(queueLayout);
    if (area.value) observer.observe(area.value);
  }
  window.addEventListener("resize", queueLayout, { passive: true });
  queueLayout();
});
onBeforeUnmount(() => {
  observer?.disconnect();
  window.removeEventListener("resize", queueLayout);
  if (layoutFrame) cancelAnimationFrame(layoutFrame);
  if (scrollFrame) cancelAnimationFrame(scrollFrame);
});
</script>
<template>
  <div
    class="numbered-editor"
    :class="{ 'has-line-numbers': showNumbers, 'is-disabled': disabled }"
    :style="{ '--line-number-digits': digits }"
    @click.self="area?.focus()"
  >
    <div ref="mirror" class="editor-lines" aria-hidden="true">
      <div
        v-for="(line, index) in lines"
        :key="index"
        class="editor-line"
        :data-line="start + index"
      >
        {{ line || "\u200b" }}
      </div>
    </div>
    <textarea
      ref="area"
      v-model="text"
      class="result-text"
      :aria-label="label"
      :placeholder="placeholder"
      :disabled="disabled"
      spellcheck="false"
      @scroll.passive="syncScroll"
    />
  </div>
</template>
