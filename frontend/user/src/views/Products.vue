<template>
  <div class="products-page qshan-products-page min-h-screen bg-background pb-16 text-foreground">
    <ProductCatalog home-route-name="products" heading="h1" @category-name="seoCategoryName = $event" />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { usePageSeo } from '../composables/usePageSeo'
import ProductCatalog from '../components/ProductCatalog.vue'

const { t } = useI18n()
const route = useRoute()

const seoCategoryName = ref('')
usePageSeo({
  canonicalPath: () => route.path,
  title: () => {
    if (route.name === 'category-products') {
      return seoCategoryName.value || t('nav.products')
    }
    return t('nav.products')
  },
})
</script>
