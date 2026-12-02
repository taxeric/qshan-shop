<template>
  <div class="qshan-home">
    <section
      v-if="showHero"
      class="qshan-hero qshan-width"
      :class="{ 'qshan-hero--compact': !heroBanner }"
      @touchstart="onBannerTouchStart"
      @touchend="onBannerTouchEnd"
    >
      <div class="qshan-hero-copy">
        <h1>{{ heroBanner ? heroTitle : t('qshan.home.title') }}</h1>
        <p v-if="displaySubtitle">{{ displaySubtitle }}</p>
        <button v-if="heroBanner" type="button" class="qshan-hero-action" @click="goToHeroLink">
          {{ heroPrimaryButtonText }} <ArrowUpRight aria-hidden="true" />
        </button>
        <a v-else href="#home-catalog" class="qshan-hero-action">
          {{ t('qshan.home.browse') }} <ArrowDown aria-hidden="true" />
        </a>
      </div>
      <div class="qshan-hero-media" :class="{ 'qshan-hero-media--pixel': !heroImage }">
        <img
          :src="heroImage || winterCity"
          alt=""
          fetchpriority="high"
          class="qshan-hero-image"
        />
      </div>
      <div v-if="bannerCount > 1" class="qshan-hero-controls">
        <button
          v-for="(_, index) in banners"
          :key="index"
          type="button"
          :class="{ 'is-active': index === currentBannerIndex }"
          :aria-label="t('common.switchBanner', { n: index + 1 })"
          :aria-current="index === currentBannerIndex"
          @click="selectHeroBanner(index)"
        />
      </div>
    </section>

    <section id="home-catalog" class="qshan-catalog-section" :aria-label="t('nav.products')">
      <ProductCatalog
        :heading="showHero ? 'h2' : 'h1'"
        :layout="isListMode ? 'list' : 'grid'"
        :category-preview-limit="3"
        @category-name="seoCategoryName = $event"
      />
    </section>

    <section v-if="latestSectionVisible && posts.length" class="qshan-journal qshan-width">
      <header>
        <h2>{{ t('home.latest.title') }}</h2>
        <div>
          <RouterLink v-if="blogEnabled" to="/blog">{{ t('nav.blog') }} <ArrowUpRight aria-hidden="true" /></RouterLink>
          <RouterLink v-if="noticeEnabled" to="/notice">{{ t('nav.notice') }} <ArrowUpRight aria-hidden="true" /></RouterLink>
        </div>
      </header>
      <RouterLink v-for="post in posts" :key="post.id" :to="`/blog/${post.slug}`" class="qshan-journal-row">
        <div class="qshan-journal-meta">
          <time :datetime="post.published_at">{{ formatDate(post.published_at) }}</time>
          <span
            v-if="post.type === 'notice' || post.type === 'blog'"
            class="qshan-journal-type"
            :class="{ 'qshan-journal-type--notice': post.type === 'notice' }"
          >{{ t(post.type === 'notice' ? 'nav.notice' : 'nav.blog') }}</span>
        </div>
        <h3>{{ getLocalizedText(post.title) }}</h3>
        <ArrowUpRight aria-hidden="true" />
      </RouterLink>
    </section>

    <AnnouncementModal
      v-if="activeAnnouncement"
      :announcement="activeAnnouncement"
      :visible="announcementVisible"
      @update:visible="announcementVisible = $event"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowDown, ArrowUpRight } from 'lucide-vue-next'
import winterCity from '../assets/qshan/winter-city.webp'
import { postAPI } from '../api'
import { useLocalized } from '../composables/useProduct'
import { useBannerCarousel } from '../composables/useBannerCarousel'
import { usePageSeo } from '../composables/usePageSeo'
import { useAppStore } from '../stores/app'
import ProductCatalog from '../components/ProductCatalog.vue'
import AnnouncementModal from '../components/AnnouncementModal.vue'
import { useAnnouncement, type HomeAnnouncement } from '../composables/useAnnouncement'

const { t } = useI18n()
const { getLocalizedText } = useLocalized()
const appStore = useAppStore()

const templateMode = computed(() => appStore.config?.template_mode || 'card')
const navBuiltin = computed(() => (appStore.config?.nav_config as { builtin?: Record<string, boolean> } | undefined)?.builtin)
const blogEnabled = computed(() => navBuiltin.value?.blog !== false)
const noticeEnabled = computed(() => navBuiltin.value?.notice !== false)
const latestSectionVisible = computed(() => blogEnabled.value || noticeEnabled.value)
const isListMode = computed(() => templateMode.value === 'list')

// ==================== Shared State ====================
const posts = ref<any[]>([])

const { shouldShow } = useAnnouncement()
const activeAnnouncement = ref<HomeAnnouncement | null>(null)
const announcementVisible = ref(false)

// ==================== Banner Carousel ====================
const {
  banners,
  currentBannerIndex,
  bannerCount,
  heroBanner,
  heroImage,
  heroTitle,
  heroPrimaryButtonText,
  loadBanners,
  selectHeroBanner,
  goToHeroLink,
  onBannerTouchStart,
  onBannerTouchEnd,
  stopHeroAutoPlay,
} = useBannerCarousel()

const displaySubtitle = computed(() => heroBanner.value
  ? getLocalizedText(heroBanner.value.subtitle)
  : t('qshan.home.description'))

// ==================== SEO ====================
const route = useRoute()
const showHero = computed(() => route.name === 'home' || Boolean(heroBanner.value))
const seoCategoryName = ref('')
usePageSeo({
  canonicalPath: () => route.path,
  title: () => {
    if (route.name === 'category-products') {
      return seoCategoryName.value || t('nav.products')
    }
    if (route.name === 'products') return t('nav.products')
    return undefined
  },
})

// ==================== Card Mode ====================
const formatDate = (dateString: string) => {
  if (!dateString) return ''
  return new Date(dateString).toLocaleDateString()
}

const loadLatestPosts = async () => {
  if (!latestSectionVisible.value) return
  try {
    const params: Record<string, unknown> = { page: 1, page_size: 4 }
    if (blogEnabled.value && !noticeEnabled.value) params.type = 'blog'
    if (!blogEnabled.value && noticeEnabled.value) params.type = 'notice'
    const response = await postAPI.list(params)
    posts.value = response.data.data || []
  } catch (error) {
    console.error('Failed to load posts:', error)
  }
}

// ==================== Lifecycle ====================
const showAnnouncementIfNeeded = () => {
  const announcement = appStore.config?.announcement as HomeAnnouncement | undefined
  if (announcement && shouldShow(announcement)) {
    activeAnnouncement.value = announcement
    announcementVisible.value = true
  }
}

onMounted(async () => {
  await appStore.loadConfig()
  await Promise.all([loadBanners(), loadLatestPosts()])
  showAnnouncementIfNeeded()
})

onUnmounted(() => {
  stopHeroAutoPlay()
})
</script>
