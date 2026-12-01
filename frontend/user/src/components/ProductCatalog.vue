<template>
  <div ref="rootRef" class="qshan-width qshan-catalog">
    <header class="qshan-catalog-header">
      <component :is="heading">{{ t('nav.products') }}</component>
      <form class="qshan-search" role="search" @submit.prevent="onSearch">
        <Search aria-hidden="true" />
        <input
          v-model="searchQuery"
          type="search"
          :placeholder="t('products.searchPlaceholder')"
          :aria-label="t('products.searchPlaceholder')"
        />
        <button v-if="searchQuery" type="button" :aria-label="t('products.clearFilters')" @click="clearSearch">
          <X aria-hidden="true" />
        </button>
      </form>
    </header>

    <nav v-if="categoryGroups.length" class="qshan-category-panel" :aria-label="t('products.categoryLabel')">
      <div class="qshan-category-label" aria-hidden="true">
        <LayoutGrid />
        {{ t('products.categoryLabel') }}
      </div>
      <div class="qshan-categories">
        <button type="button" :aria-pressed="!selectedCategory" @click="selectCategory(null)">
          <span>{{ t('products.allCategories') }}</span>
          <ChevronRight aria-hidden="true" />
        </button>
        <button
          v-for="group in categoryGroups"
          :key="group.id"
          type="button"
          :aria-pressed="activeGroup?.id === group.id"
          @click="selectCategory(group.id)"
        >
          <span>{{ getLocalizedText(group.name) }}</span>
          <ChevronRight aria-hidden="true" />
        </button>
      </div>
      <div v-if="activeGroup?.children.length" class="qshan-subcategories">
        <button
          v-for="child in activeGroup.children"
          :key="child.id"
          type="button"
          :aria-pressed="selectedCategory === child.id"
          @click="selectCategory(child.id)"
        >
          <span>{{ getLocalizedText(child.name) }}</span>
        </button>
      </div>
    </nav>

    <div class="qshan-products" :aria-busy="loading">
      <div v-if="loading" :class="isList ? 'qshan-list-group' : gridClass" aria-hidden="true">
        <template v-if="isList">
          <div v-for="i in 8" :key="i" class="flex items-center gap-3 px-2 py-2 md:px-3">
            <div class="h-12 w-12 shrink-0 rounded-xl theme-skeleton"></div>
            <div class="h-4 w-1/3 rounded theme-skeleton"></div>
            <div class="ml-auto h-5 w-20 rounded theme-skeleton"></div>
          </div>
        </template>
        <div v-for="i in 12" v-else :key="i" class="qshan-catalog-placeholder bg-card">
          <div class="qshan-placeholder-cover theme-skeleton"></div>
          <div class="space-y-2">
            <div class="h-4 w-4/5 theme-skeleton"></div>
            <div class="h-3 w-3/5 theme-skeleton"></div>
          </div>
          <div class="qshan-placeholder-price h-11 theme-skeleton"></div>
        </div>
      </div>

      <template v-else-if="groups.length > 0">
        <!-- 列表模式：每个分类是一张价目表，表头一行、商品一行一条 -->
        <template v-if="isList">
          <section v-for="group in groups" :key="group.categoryId ?? 'uncategorized'" class="qshan-catalog-group qshan-list-group">
            <div class="flex items-center gap-3 px-2 pb-2 pt-1.5 md:px-3 md:pt-2">
              <img v-if="group.categoryIcon" :src="getImageUrl(group.categoryIcon)" alt="" loading="lazy" class="h-8 w-8 shrink-0 rounded-[10px] object-cover" />
              <h2 class="min-w-0 truncate text-[17px] font-bold tracking-tight md:text-[19px]">{{ group.categoryName }}</h2>
              <span class="shrink-0 rounded-full bg-secondary px-2 text-xs font-semibold leading-[22px] tabular-nums text-muted-foreground">{{ group.products.length }}</span>
              <button
                v-if="group.categoryId && selectedCategory !== group.categoryId"
                type="button"
                class="qshan-group-link ml-auto"
                @click="selectCategory(group.categoryId)"
              >
                {{ t('home.featured.viewAll') }}
                <ChevronRight class="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
            <div class="hidden items-center gap-x-4 px-3 pb-2 text-xs text-muted-foreground" :class="rowColsClass" aria-hidden="true">
              <span>{{ t('bottomNav.products') }}</span>
              <span>{{ t('productDetail.fulfillmentLabel') }}</span>
              <span>{{ t('quickBuy.stock') }}</span>
              <span class="text-right">{{ t('products.price') }}</span>
              <span></span>
            </div>
            <div class="flex flex-col gap-1.5">
              <ProductCard
                v-for="product in group.products"
                :key="product.id"
                :product="product"
                row
                @quick-buy="openQuickBuy"
              />
            </div>
          </section>
        </template>

        <template v-else>
          <section v-for="group in groups" :key="group.categoryId ?? 'uncategorized'" class="qshan-catalog-group">
            <div class="qshan-group-heading flex items-center gap-3">
              <img v-if="group.categoryIcon" :src="getImageUrl(group.categoryIcon)" alt="" loading="lazy" class="h-9 w-9 shrink-0 rounded-[11px] object-cover" />
              <h2 class="min-w-0 truncate text-[19px] font-bold tracking-tight md:text-[22px]">{{ group.categoryName }}</h2>
              <!-- 分页下一页里未必装得下整个分类，可点进去看全部 -->
              <button
                v-if="group.categoryId && selectedCategory !== group.categoryId"
                type="button"
                class="qshan-group-link ml-auto"
                @click="selectCategory(group.categoryId)"
              >
                {{ t('home.featured.viewAll') }}
                <ChevronRight class="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
            <div :class="gridClass">
              <ProductCard
                v-for="product in group.products"
                :key="product.id"
                :product="product"
                @quick-buy="openQuickBuy"
              />
            </div>
          </section>
        </template>

        <PaginationNav
          :current-page="currentPage"
          :total-pages="totalPages"
          :loading="loading"
          compact
          :scroll-top="false"
          @change-page="changePage"
        />
      </template>

      <EmptyState
        v-else
        size="lg"
        :icon="(searchQuery || selectedCategory) ? 'search' : 'package'"
        :title="(searchQuery || selectedCategory) ? t('products.emptyFiltered') : t('products.empty')"
      >
        <template v-if="searchQuery || selectedCategory" #action>
          <Button variant="secondary" @click="clearSearch(); selectCategory(null)">
            {{ t('products.clearFilters') }}
          </Button>
        </template>
      </EmptyState>
    </div>

    <ProductQuickBuy
      v-if="quickBuyProduct"
      :product="quickBuyProduct"
      :visible="quickBuyVisible"
      @update:visible="quickBuyVisible = $event"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, LayoutGrid, Search, X } from 'lucide-vue-next'
import { getImageUrl } from '../utils/image'
import { useLocalized } from '../composables/useProduct'
import { useProductList } from '../composables/useProductList'
import { useProductListGroups } from '../composables/useProductListGroups'
import ProductCard, { rowColsClass } from './ProductCard.vue'
import ProductQuickBuy from './ProductQuickBuy.vue'
import PaginationNav from './PaginationNav.vue'
import EmptyState from './EmptyState.vue'
import { Button } from '@/components/ui/button'

const props = withDefaults(defineProps<{
  /** 取消分类筛选后回到的路由 */
  homeRouteName?: string
  /** grid：卡片网格；list：紧凑的横条，一屏能看更多商品 */
  layout?: 'grid' | 'list'
  heading?: 'h1' | 'h2'
  categoryPreviewLimit?: number
}>(), {
  homeRouteName: 'home',
  layout: 'grid',
  heading: 'h2',
})

const emit = defineEmits<{
  /** 当前选中分类的本地化名称（未选为空串），供页面设置 SEO 标题 */
  categoryName: [name: string]
}>()

const { t } = useI18n()
const rootRef = ref<HTMLElement | null>(null)
const { getLocalizedText } = useLocalized()

const {
  loading,
  products,
  selectedCategory,
  searchQuery,
  currentPage,
  totalPages,
  categoryGroups,
  categoryMap,
  selectCategory,
  changePage,
  clearSearch,
  onSearch,
  initialize,
  cleanup,
} = useProductList({
  pageSize: 24,
  categoryPreviewLimit: props.categoryPreviewLimit,
  homeRouteName: props.homeRouteName,
  // 首页商品区上面还有横幅，翻页后回到商品区顶部（留出固定导航栏的高度），而不是整页顶部
  getScrollTop: () => Math.max(0, (rootRef.value?.getBoundingClientRect().top ?? 0) + window.scrollY - 96),
})

const groups = useProductListGroups(products, categoryMap)

const isList = computed(() => props.layout === 'list')
const gridClass = 'qshan-product-grid'

// 选中的是子分类时，高亮它所属的一级分类
const activeGroup = computed(() => {
  const id = selectedCategory.value
  if (!id) return undefined
  return categoryGroups.value.find((group) => group.id === id || group.children.some((child) => child.id === id))
})

const selectedName = computed(() => {
  const category = selectedCategory.value ? categoryMap.value.get(selectedCategory.value) : undefined
  return category ? getLocalizedText(category.name) : ''
})
watch(selectedName, (name) => emit('categoryName', name))

const quickBuyProduct = ref<any>(null)
const quickBuyVisible = ref(false)
const openQuickBuy = (product: any) => {
  quickBuyProduct.value = product
  quickBuyVisible.value = true
}

onMounted(initialize)
onUnmounted(cleanup)
</script>
