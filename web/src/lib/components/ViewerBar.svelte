<script lang="ts">
  import type { Snippet } from 'svelte'

  // The top bar of the viewer dialog: the file's name and its actions. Viewer
  // and TextEditor both render it, so the bar keeps its shape when a text file
  // opens in the editor. The buttons come from the caller and keep its styles.
  interface Props {
    name: string
    right: Snippet
  }
  let { name, right }: Props = $props()
</script>

<div class="bar">
  <span class="name one-line">{name}</span>
  <div class="right">
    {@render right()}
  </div>
</div>

<style>
  .bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    padding: 0.625rem 1rem;
    border-bottom: 1px solid var(--border);
  }
  .name {
    font-weight: 600;
  }
  .right {
    display: flex;
    gap: 0.5rem;
    flex-shrink: 0;
  }
  @media (max-width: 768px) {
    .bar {
      padding: calc(0.25rem + env(safe-area-inset-top)) 0.5rem 0.25rem 1rem;
    }
  }
</style>
