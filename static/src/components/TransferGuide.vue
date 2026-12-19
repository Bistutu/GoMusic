<script setup lang="ts">
import { computed } from "vue";
import type { Copy } from "../i18n";
import sponsorImage from "../assets/approve.jpg";
const props = defineProps<{ t: Copy }>();
const leaderboardParts = computed(() =>
  props.t.sponsorUpdated.split(" · ").map((part) => part.trim()),
);
const leaderboardTitle = computed(
  () => leaderboardParts.value[0] || props.t.sponsorUpdated,
);
const leaderboardDate = computed(() => leaderboardParts.value[1] || "");
const sponsors = [
  ["冰楠 ₿.Ξ 🧘", 188],
  ["高胖胖", 101],
  ["不疯就行", 100],
  ["魏鹏程", 88],
  ["什么长发及腰不如短发凉", 87],
  ["Youyo🍊", 66],
  ["安分wa", 50],
  ["高小伦", 50],
  ["平", 30],
  ["匿名用户", 30],
];
</script>
<template>
  <div class="help-section">
    <section id="guide" class="card guide-card" aria-labelledby="guide-heading">
      <h2 id="guide-heading">{{ t.guide }}</h2>
      <ol>
        <li>{{ t.guideOneBody }}</li>
        <li>{{ t.guideTwoBody }}</li>
        <li>
          {{ t.guideOpen }}
          <a
            href="https://www.tunemymusic.com/transfer"
            target="_blank"
            rel="noopener noreferrer"
            >TuneMyMusic</a
          >
          {{ t.or }}
          <a
            href="https://www.spotlistr.com"
            target="_blank"
            rel="noopener noreferrer"
            >Spotlistr</a
          >
        </li>
        <li>{{ t.guideThreeBody }}</li>
      </ol>
      <div class="faq-list">
        <details class="faq-details">
          <summary class="faq-summary">{{ t.transferFaqTitle }}</summary>
          <div class="faq-body">
            <ol>
              <li>{{ t.transferFaqStep1 }}</li>
              <li>{{ t.transferFaqStep2 }}</li>
              <li>{{ t.transferFaqStep3 }}</li>
            </ol>
            <p class="faq-note">{{ t.transferFaqNote }}</p>
          </div>
        </details>
        <details class="faq-details">
          <summary class="faq-summary">{{ t.faqIncompleteTitle }}</summary>
          <div class="faq-body">
            <p>{{ t.faqIncompleteBody }}</p>
          </div>
        </details>
        <details class="faq-details">
          <summary class="faq-summary">{{ t.faqBatchTitle }}</summary>
          <div class="faq-body">
            <p>{{ t.faqBatchBody }}</p>
          </div>
        </details>
        <details class="faq-details">
          <summary class="faq-summary">{{ t.faqOriginalTitle }}</summary>
          <div class="faq-body">
            <p>{{ t.faqOriginalBody }}</p>
          </div>
        </details>
        <details class="faq-details">
          <summary class="faq-summary">{{ t.faqPrivacyTitle }}</summary>
          <div class="faq-body">
            <p>{{ t.faqPrivacyBody }}</p>
          </div>
        </details>
      </div>
    </section>
    <section
      class="support card support-card"
      aria-labelledby="support-heading"
    >
      <h2 id="support-heading">{{ t.sponsor }}</h2>
      <p>{{ t.sponsorBody }}</p>
      <div class="sponsor-content">
        <a
          class="sponsor-image"
          :href="sponsorImage"
          target="_blank"
          rel="noopener noreferrer"
          :aria-label="t.sponsorEnlarge"
        >
          <img
            :src="sponsorImage"
            alt="WeChat"
            loading="lazy"
            decoding="async"
            fetchpriority="low"
            width="320"
            height="320"
          />
          <span>{{ t.sponsorEnlarge }}</span>
        </a>
        <div class="supporter-table">
          <div class="leaderboard-header">
            <h3 class="leaderboard-title">{{ leaderboardTitle }}</h3>
            <span v-if="leaderboardDate" class="leaderboard-date">{{
              leaderboardDate
            }}</span>
          </div>
          <div class="sponsor-table-wrap">
            <table class="sponsor-table">
              <caption class="sr-only">
                {{
                  t.sponsorUpdated
                }}
              </caption>
              <thead>
                <tr>
                  <th>{{ t.sponsorNumber }}</th>
                  <th>{{ t.sponsorName }}</th>
                  <th>{{ t.sponsorAmount }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(sponsor, i) in sponsors" :key="i">
                  <td>
                    <span
                      class="leaderboard-rank"
                      :class="i < 3 ? `is-top-${i + 1}` : ''"
                      >{{ i + 1 }}</span
                    >
                  </td>
                  <td class="leaderboard-name">{{ sponsor[0] }}</td>
                  <td class="leaderboard-amount">¥{{ sponsor[1] }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>
