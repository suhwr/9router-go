<script lang="ts" generics="Id extends string">
  let {
    tabs,
    active,
    label,
    onselect
  }: {
    tabs: readonly { id: Id; label: string; icon: string }[]
    active: Id
    label: string
    onselect: (id: Id) => void
  } = $props()

  // The tab is kept in the address, so a reload or a link opens it again.
  function select(id: Id) {
    window.history.replaceState(window.history.state, '', `#${id}`)
    onselect(id)
  }

  // On a phone the open tab can sit outside the visible part of the bar.
  let bar: HTMLElement | undefined = $state()
  $effect(() => {
    void active
    const tab = bar?.querySelector<HTMLElement>('[aria-current]')
    if (bar && tab) bar.scrollLeft = tab.offsetLeft - bar.offsetLeft - (bar.clientWidth - tab.clientWidth) / 2
  })
</script>

<nav
  bind:this={bar}
  aria-label={label}
  class="flex items-center gap-1.5 p-1 rounded-xl bg-surface border border-border-subtle overflow-x-auto custom-scrollbar shrink-0"
>
  {#each tabs as tab (tab.id)}
    <button
      type="button"
      onclick={() => select(tab.id)}
      aria-current={active === tab.id ? 'page' : undefined}
      class="flex items-center gap-2 min-h-11 sm:min-h-0 px-3.5 py-2 rounded-lg text-xs font-semibold whitespace-nowrap transition-colors cursor-pointer {active === tab.id
        ? 'bg-primary text-white shadow-sm'
        : 'text-text-muted hover:text-text-main hover:bg-surface-2'}"
    >
      <span class="material-symbols-outlined text-[17px]" aria-hidden="true">{tab.icon}</span>
      <span>{tab.label}</span>
    </button>
  {/each}
</nav>
