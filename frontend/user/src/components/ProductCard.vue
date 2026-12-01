<template>
  <!-- row：列表模式的表格行。列宽与 ProductCatalog 里的表头保持一致（见 rowColsClass） -->
  <article
    v-if="row"
    class="qshan-product-row group relative items-center gap-x-4 bg-secondary/60 p-2 max-md:flex max-md:gap-3 md:px-3"
    :class="rowColsClass"
  >
    <div class="flex min-w-0 items-center gap-3 max-md:flex-1">
      <div class="qshan-product-icon" aria-hidden="true">
        <span class="qshan-box-glyph"></span>
        <img v-if="hasImage" :src="displayImageSrc" alt="" loading="lazy" decoding="async" @error="handleImageError" />
      </div>
      <div class="min-w-0">
        <h3 class="flex items-center gap-2 text-sm font-semibold leading-snug md:text-[15px]">
          <RouterLink class="qshan-product-link line-clamp-2 md:line-clamp-1" :to="'/products/' + product.slug">
            {{ title }}
          </RouterLink>
          <span v-if="flag" class="qshan-product-flag shrink-0 max-md:hidden" :class="flag.class">{{ flag.label }}</span>
        </h3>
        <!-- 小屏没有独立的列，交付方式和库存并到标题下面 -->
        <p v-if="description" class="mt-0.5 truncate text-[13px] text-muted-foreground max-md:hidden">{{ description }}</p>
        <p class="mt-1 flex items-center gap-1.5 truncate text-xs text-muted-foreground empty:hidden">
          <span class="inline-flex min-w-0 items-center gap-1 overflow-hidden whitespace-nowrap md:hidden">
            <Zap v-if="product.fulfillment_type === 'auto'" class="h-3 w-3 shrink-0 fill-current text-info" aria-hidden="true" />
            <Clock v-else class="h-3 w-3 shrink-0 text-amber-600 dark:text-amber-300" aria-hidden="true" />
            {{ getFulfillmentTypeLabel(product.fulfillment_type) }}
          </span>
          <span class="shrink-0 md:hidden" :class="stock.text">{{ getStockStatusLabel(product) }}</span>
          <span v-for="(tag, tagIndex) in (product.tags ?? []).slice(0, maxTags)" :key="tagIndex" class="truncate rounded bg-card px-1.5 leading-5 max-md:hidden">
            {{ tag }}
          </span>
        </p>
      </div>
    </div>

    <span class="max-md:hidden">
      <span
        class="inline-flex h-6 items-center gap-1 rounded-full bg-card px-2.5 text-xs font-medium text-foreground"
      >
        <Zap v-if="product.fulfillment_type === 'auto'" class="h-3 w-3 shrink-0 fill-current text-info" aria-hidden="true" />
        <Clock v-else class="h-3 w-3 shrink-0 text-amber-600 dark:text-amber-300" aria-hidden="true" />
        {{ getFulfillmentTypeLabel(product.fulfillment_type) }}
      </span>
    </span>

    <span class="flex min-w-0 items-center gap-1.5 text-[13px] max-md:hidden" :class="stock.text">
      <span class="size-1.5 shrink-0" :class="stock.dot" aria-hidden="true"></span>
      <span class="truncate">{{ getStockStatusLabel(product) }}</span>
    </span>

    <div class="flex shrink-0 flex-col items-end tabular-nums">
      <span v-if="price.discounted" class="theme-price-original text-[11px] leading-tight"
        :aria-label="t('products.originalPriceAria', { price: formatPrice(product.price_amount, siteCurrency) })">
        {{ formatPrice(product.price_amount, siteCurrency) }}
      </span>
      <span class="qshan-price-display flex items-baseline gap-1 whitespace-nowrap" :class="price.class" :aria-label="price.aria">
        <b class="qshan-digits text-[19px] leading-tight">{{ formatPrice(price.amount, '') }}</b>
        <span v-if="siteCurrency" class="text-[11px] font-semibold text-muted-foreground">{{ siteCurrency }}</span>
      </span>
    </div>

    <button
      type="button"
      class="qshan-product-buy justify-center gap-1.5 px-2 text-[13px] font-semibold"
      :aria-label="soldOut ? t('quickBuy.soldOut') : t('products.quickBuyAria')"
      :disabled="soldOut"
      @click="$emit('quickBuy', product)"
    >
      <ShoppingCart class="size-4" aria-hidden="true" />
      <span class="max-md:hidden">{{ soldOut ? t('quickBuy.soldOut') : t('products.quickBuy') }}</span>
    </button>
  </article>

  <article v-else class="qshan-product-card">
    <div class="qshan-package-stage" :data-palette="coverPalette" aria-hidden="true">
      <div class="qshan-package">
        <div class="qshan-package-label">
          <img v-if="hasImage" :src="displayImageSrc" alt="" loading="lazy" decoding="async" @error="handleImageError" />
          <span v-else-if="coverMark" class="qshan-package-mark">{{ coverMark }}</span>
          <span v-else class="qshan-box-glyph"></span>
        </div>
      </div>
    </div>
    <div class="qshan-product-info">
      <h3>
        <RouterLink class="qshan-product-link" :to="`/products/${product.slug}`">{{ title }}</RouterLink>
      </h3>
      <div class="qshan-product-meta">
        <span class="inline-flex items-center gap-1.5">
          <Zap v-if="product.fulfillment_type === 'auto'" class="size-3.5 shrink-0" aria-hidden="true" />
          <Clock v-else class="size-3.5 shrink-0" aria-hidden="true" />
          {{ getFulfillmentTypeLabel(product.fulfillment_type) }}
        </span>
        <span v-if="!soldOut" class="qshan-stock" :class="stock.text">
          <span class="size-1.5 shrink-0" :class="stock.dot" aria-hidden="true"></span>
          {{ getStockStatusLabel(product) }}
        </span>
      </div>
      <div v-if="flag || product.tags?.length" class="qshan-product-tags">
        <span v-if="flag" class="qshan-product-flag" :class="flag.class">{{ flag.label }}</span>
        <span v-for="(tag, index) in (product.tags ?? []).slice(0, maxTags)" :key="index" class="qshan-product-tag">{{ tag }}</span>
      </div>
    </div>

    <div class="qshan-product-bottom">
      <div class="qshan-product-price">
        <span v-if="price.discounted" class="theme-price-original text-xs"
          :aria-label="t('products.originalPriceAria', { price: formatPrice(product.price_amount, siteCurrency) })">
          {{ formatPrice(product.price_amount, siteCurrency) }}
        </span>
        <span :class="price.class" :aria-label="price.aria">
          <b class="qshan-digits">{{ formatPrice(price.amount, '') }}</b>
          <span v-if="siteCurrency">{{ siteCurrency }}</span>
        </span>
      </div>
      <button
        type="button"
        class="qshan-product-buy"
        :aria-label="soldOut ? t('quickBuy.soldOut') : t('products.quickBuyAria')"
        :disabled="soldOut"
        @click="$emit('quickBuy', product)"
      >
        {{ soldOut ? t('quickBuy.soldOut') : t('products.quickBuy') }}
        <ChevronRight v-if="!soldOut" aria-hidden="true" />
      </button>
    </div>
  </article>
</template>

<script lang="ts">
/** 列表模式的列：商品 | 交付方式 | 库存 | 价格 | 购买。表头和每一行共用，才能对齐 */
export const rowColsClass = 'md:grid md:grid-cols-[minmax(0,1fr)_6.5rem_8.5rem_8rem_5.25rem]'
</script>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, ref, watch } from 'vue'
import { ChevronRight, Clock, ShoppingCart, Zap } from 'lucide-vue-next'
import { getFirstImageUrl, getImageUrl } from '../utils/image'
import { useLocalized, useProductLabels } from '../composables/useProduct'

const props = withDefaults(defineProps<{
  product: any
  maxTags?: number
  /** 列表模式的表格行，需放在使用 rowColsClass 表头的容器里 */
  row?: boolean
}>(), {
  maxTags: 2,
  row: false,
})

defineEmits<{
  quickBuy: [product: any]
}>()

const { t } = useI18n()
const { getLocalizedText, siteCurrency, formatPrice } = useLocalized()
const { getFulfillmentTypeLabel, getStockStatusLabel, isSoldOut, hasPromotionPrice, getPromotionPriceAmount, hasPromotionRules, hasWholesalePrices, getCardExclusivePrice } = useProductLabels()
const exclusivePrice = computed(() => getCardExclusivePrice(props.product))

const title = computed(() => getLocalizedText(props.product.title))
const coverMark = computed(() => title.value.match(/[\p{L}\p{N}]{1,2}/u)?.[0]?.toUpperCase() ?? '')
const coverPalette = computed(() => Math.abs(Number(props.product.category?.id) || 0) % 4)
const soldOut = computed(() => isSoldOut(props.product))
const description = computed(() => getLocalizedText(props.product.description))

const price = computed(() => {
  const p = props.product
  if (exclusivePrice.value !== null) {
    return { amount: exclusivePrice.value, discounted: true, class: 'text-warning', aria: undefined }
  }
  if (hasPromotionPrice(p)) {
    const amount = getPromotionPriceAmount(p)
    return { amount, discounted: true, class: 'theme-price-promotion', aria: t('products.promotionPriceAria', { price: formatPrice(amount, siteCurrency.value) }) }
  }
  return { amount: p.price_amount, discounted: false, class: soldOut.value ? 'text-muted-foreground' : '', aria: t('products.priceAria', { price: formatPrice(p.price_amount, siteCurrency.value) }) }
})

// 商品卡只展示优先级最高的优惠标记
const deal = computed(() => {
  const p = props.product
  if (exclusivePrice.value !== null) return { label: t('products.memberPriceTag'), class: 'bg-amber-400 text-black' }
  if (hasPromotionPrice(p)) return { label: t('products.promotionTag'), class: 'bg-danger text-white' }
  if (hasWholesalePrices(p)) return { label: t('products.wholesaleTag'), class: 'bg-success text-white dark:bg-emerald-950 dark:text-emerald-200' }
  if (hasPromotionRules(p)) return { label: t('products.promotionBadge'), class: 'bg-warm text-white dark:bg-amber-900 dark:text-amber-200' }
  return null
})

const flag = computed(() => soldOut.value
  ? { label: t('products.stockStatus.outOfStock'), class: 'bg-foreground text-background' }
  : deal.value)

const stock = computed(() => ({
  low_stock: { text: 'font-medium text-warning', dot: 'bg-warning' },
  out_of_stock: { text: 'text-muted-foreground', dot: 'bg-muted-foreground/50' },
} as Record<string, { text: string; dot: string }>)[props.product?.stock_status] ?? { text: 'text-muted-foreground', dot: 'bg-success' })

const imageErrored = ref(false)
const attemptIdx = ref(0)

const imageCandidates = computed<string[]>(() => {
  const arr: string[] = []
  const primary = getFirstImageUrl(props.product?.images)
  if (primary) arr.push(primary)
  const categoryIcon = props.product?.category?.icon
  if (categoryIcon) {
    const resolved = getImageUrl(categoryIcon)
    if (resolved && resolved !== primary) arr.push(resolved)
  }
  return arr
})

const displayImageSrc = computed(() => imageCandidates.value[attemptIdx.value] ?? '')
const hasImage = computed(() => Boolean(displayImageSrc.value) && !imageErrored.value)

watch(imageCandidates, () => {
  attemptIdx.value = 0
  imageErrored.value = false
}, { deep: true })

const handleImageError = () => {
  if (attemptIdx.value < imageCandidates.value.length - 1) {
    attemptIdx.value++
  } else {
    imageErrored.value = true
  }
}
</script>
