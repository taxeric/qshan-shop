<template>
  <p class="mt-8 border-t pt-4 text-xs text-muted-foreground">
    {{ t('qshan.source') }}
    <a
      href="https://github.com/dujiao-next/dujiao-next"
      target="_blank"
      rel="noopener noreferrer"
      class="ml-1 underline underline-offset-2 hover:text-foreground"
    >Dujiao-Next</a>
  </p>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
</script>
