<script lang="ts">
  import type { ComboGroup } from '../../api/client'
  import Button from '../../lib/ui/Button.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import Modal from '../../lib/ui/Modal.svelte'
  import { isReservedGroupSlug, slugifyGroupName } from './groups'

  interface Props {
    isOpen: boolean
    editingGroup: ComboGroup | null
    existingSlugs: string[]
    isSaving?: boolean
    onClose: () => void
    onSave: (data: { slug: string; name: string; description: string }) => Promise<void> | void
  }

  let {
    isOpen,
    editingGroup,
    existingSlugs,
    isSaving = false,
    onClose,
    onSave,
  }: Props = $props()

  let name = $state('')
  let slug = $state('')
  let description = $state('')
  let slugEdited = $state(false)
  let nameError = $state('')
  let slugError = $state('')

  $effect(() => {
    if (!isOpen) return
    name = editingGroup?.name || ''
    slug = editingGroup?.slug || ''
    description = editingGroup?.description || ''
    slugEdited = Boolean(editingGroup)
    nameError = ''
    slugError = ''
  })

  function handleNameInput(value: string) {
    name = value
    nameError = ''
    if (!slugEdited) {
      slug = value.trim() ? slugifyGroupName(value, existingSlugs, editingGroup?.slug) : ''
      slugError = ''
    }
  }

  function handleSlugInput(value: string) {
    slugEdited = true
    slug = value.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+/, '')
    slugError = ''
  }

  function validate(): boolean {
    const trimmedName = name.trim()
    if (!trimmedName) {
      nameError = 'Group name is required'
      return false
    }
    const cleanSlug = (slug || slugifyGroupName(trimmedName, existingSlugs, editingGroup?.slug))
      .toLowerCase()
      .replace(/^-+|-+$/g, '')
    if (!cleanSlug) {
      slugError = 'Slug is required'
      return false
    }
    if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(cleanSlug)) {
      slugError = 'Use lowercase letters, numbers, and hyphens only'
      return false
    }
    if (isReservedGroupSlug(cleanSlug)) {
      slugError = `"${cleanSlug}" is reserved`
      return false
    }
    const editingSlugLower = editingGroup?.slug.toLowerCase()
    const duplicate = existingSlugs.some(
      (s) => s.toLowerCase() === cleanSlug && s.toLowerCase() !== editingSlugLower
    )
    if (duplicate) {
      slugError = 'Another group already uses this slug'
      return false
    }
    slug = cleanSlug
    return true
  }

  function handleSubmit(e: Event) {
    e.preventDefault()
    if (!validate()) return
    void onSave({
      slug,
      name: name.trim(),
      description: description.trim(),
    })
  }
</script>

<Modal
  {isOpen}
  {onClose}
  title={editingGroup ? 'Edit Combo Group' : 'New Combo Group'}
  size="sm"
>
  <form onsubmit={handleSubmit} class="flex flex-col gap-3.5">
    <Input
      label="Group Name"
      value={name}
      oninput={(e) => handleNameInput((e.currentTarget as HTMLInputElement).value)}
      placeholder="e.g. Coding, Production, Free Tier"
      error={nameError}
    />

    <div>
      <Input
        label="URL Slug"
        value={slug}
        oninput={(e) => handleSlugInput((e.currentTarget as HTMLInputElement).value)}
        placeholder="coding"
        error={slugError}
      />
      <p class="mt-1 font-mono text-[11px] text-text-muted truncate">
        /dashboard/combos/{slug || 'group-slug'}
      </p>
    </div>

    <div class="flex flex-col gap-1.5">
      <label for="combo-group-desc" class="text-xs font-medium text-text-main">
        Description <span class="text-text-muted font-normal">(optional)</span>
      </label>
      <input
        id="combo-group-desc"
        type="text"
        bind:value={description}
        placeholder="Short note about combos in this group"
        class="h-10 w-full rounded-lg border border-border bg-surface px-3 text-xs text-text-main placeholder:text-text-muted focus:border-brand-500 focus:outline-none"
      />
    </div>

    <div class="flex items-center justify-end gap-2 pt-2 border-t border-border-subtle">
      <Button type="button" variant="ghost" size="sm" onclick={onClose}>
        Cancel
      </Button>
      <Button type="submit" size="sm" loading={isSaving} disabled={isSaving}>
        {editingGroup ? 'Save Group' : 'Create Group'}
      </Button>
    </div>
  </form>
</Modal>
