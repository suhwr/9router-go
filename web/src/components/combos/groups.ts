import type { Combo, ComboGroup } from '../../api/client'

export const UNGROUPED_GROUP_SLUG = 'ungrouped'
export const ALL_COMBOS_GROUP_SLUG = 'all'
const RESERVED_SLUGS = new Set([UNGROUPED_GROUP_SLUG, ALL_COMBOS_GROUP_SLUG, 'new', 'combos'])

export interface ComboGroupBucket {
  slug: string
  name: string
  description?: string
  combos: Combo[]
  isSystem: boolean
  canReorderCombos: boolean
}

export interface ComboGroupsPartition {
  customGroups: ComboGroupBucket[]
  ungrouped: ComboGroupBucket
  all: ComboGroupBucket
  comboGroupByName: Map<string, ComboGroup>
}

export function isReservedGroupSlug(slug: string): boolean {
  return RESERVED_SLUGS.has(slug.trim().toLowerCase())
}

export function slugifyGroupName(
  name: string,
  existingSlugs: Iterable<string> = [],
  currentSlug?: string
): string {
  const taken = new Set<string>()
  for (const s of existingSlugs) {
    const lower = s.trim().toLowerCase()
    if (lower && lower !== currentSlug?.trim().toLowerCase()) {
      taken.add(lower)
    }
  }
  const baseRaw = name
    .toLowerCase()
    .trim()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  const base = !baseRaw || RESERVED_SLUGS.has(baseRaw) ? 'group' : baseRaw
  if (!taken.has(base) && !RESERVED_SLUGS.has(base)) {
    return base
  }
  let suffix = 2
  while (taken.has(`${base}-${suffix}`) || RESERVED_SLUGS.has(`${base}-${suffix}`)) {
    suffix++
  }
  return `${base}-${suffix}`
}

function orderCombosByNames(combos: Combo[], orderedNames: string[]): Combo[] {
  const byName = new Map<string, Combo>()
  for (const c of combos) {
    byName.set(c.name, c)
  }
  const seen = new Set<string>()
  const result: Combo[] = []
  for (const name of orderedNames) {
    const match = byName.get(name)
    if (match && !seen.has(name)) {
      seen.add(name)
      result.push(match)
    }
  }
  for (const c of combos) {
    if (!seen.has(c.name)) {
      seen.add(c.name)
      result.push(c)
    }
  }
  return result
}

export function buildComboGroupBuckets(
  combos: Combo[],
  groups: ComboGroup[] = [],
  ungroupedOrder: string[] = []
): ComboGroupsPartition {
  const comboByName = new Map<string, Combo>()
  for (const c of combos) {
    comboByName.set(c.name, c)
  }

  const assigned = new Set<string>()
  const comboGroupByName = new Map<string, ComboGroup>()
  const customGroups: ComboGroupBucket[] = []

  for (const group of groups) {
    const groupCombos: Combo[] = []
    for (const name of group.comboNames || []) {
      if (assigned.has(name)) continue
      const match = comboByName.get(name)
      if (!match) continue
      assigned.add(name)
      comboGroupByName.set(name, group)
      groupCombos.push(match)
    }
    customGroups.push({
      slug: group.slug,
      name: group.name,
      description: group.description,
      combos: groupCombos,
      isSystem: false,
      canReorderCombos: true,
    })
  }

  const ungroupedRaw = combos.filter((c) => !assigned.has(c.name))
  const ungroupedCombos = orderCombosByNames(ungroupedRaw, ungroupedOrder)

  const ungrouped: ComboGroupBucket = {
    slug: UNGROUPED_GROUP_SLUG,
    name: 'Ungrouped',
    description: 'Combos not yet placed in a custom group',
    combos: ungroupedCombos,
    isSystem: true,
    canReorderCombos: true,
  }

  const allCombos: Combo[] = [
    ...customGroups.flatMap((g) => g.combos),
    ...ungroupedCombos,
  ]

  const all: ComboGroupBucket = {
    slug: ALL_COMBOS_GROUP_SLUG,
    name: 'All Combos',
    description: 'Every LLM combo across all groups',
    combos: allCombos,
    isSystem: true,
    canReorderCombos: false,
  }

  return { customGroups, ungrouped, all, comboGroupByName }
}

export function reorderListItem<T>(list: T[], fromIndex: number, toIndex: number): T[] {
  if (
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= list.length ||
    toIndex >= list.length ||
    fromIndex === toIndex
  ) {
    return list
  }
  const next = [...list]
  const [item] = next.splice(fromIndex, 1)
  next.splice(toIndex, 0, item)
  return next
}

export function moveGroup(groups: ComboGroup[], slug: string, delta: -1 | 1): ComboGroup[] {
  const idx = groups.findIndex((g) => g.slug === slug)
  if (idx === -1) return groups
  return reorderListItem(groups, idx, idx + delta)
}

export function moveGroupToIndex(
  groups: ComboGroup[],
  fromSlug: string,
  toSlug: string
): ComboGroup[] {
  const fromIdx = groups.findIndex((g) => g.slug === fromSlug)
  const toIdx = groups.findIndex((g) => g.slug === toSlug)
  if (fromIdx === -1 || toIdx === -1) return groups
  return reorderListItem(groups, fromIdx, toIdx)
}

export function moveComboInBucket(
  groups: ComboGroup[],
  ungroupedOrder: string[],
  combos: Combo[],
  bucketSlug: string,
  comboName: string,
  toIndexOrDelta: { delta: -1 | 1 } | { targetName: string }
): { comboGroups: ComboGroup[]; comboUngroupedOrder: string[] } {
  const partition = buildComboGroupBuckets(combos, groups, ungroupedOrder)
  if (bucketSlug === UNGROUPED_GROUP_SLUG) {
    const currentOrder = partition.ungrouped.combos.map((c) => c.name)
    const fromIdx = currentOrder.indexOf(comboName)
    if (fromIdx === -1) return { comboGroups: groups, comboUngroupedOrder: currentOrder }
    const toIdx =
      'delta' in toIndexOrDelta
        ? fromIdx + toIndexOrDelta.delta
        : currentOrder.indexOf(toIndexOrDelta.targetName)
    return {
      comboGroups: groups,
      comboUngroupedOrder: reorderListItem(currentOrder, fromIdx, toIdx),
    }
  }

  const gIdx = groups.findIndex((g) => g.slug === bucketSlug)
  if (gIdx === -1) return { comboGroups: groups, comboUngroupedOrder: ungroupedOrder }
  const bucket = partition.customGroups[gIdx]
  const currentNames = bucket ? bucket.combos.map((c) => c.name) : [...groups[gIdx].comboNames]
  const fromIdx = currentNames.indexOf(comboName)
  if (fromIdx === -1) return { comboGroups: groups, comboUngroupedOrder: ungroupedOrder }
  const toIdx =
    'delta' in toIndexOrDelta
      ? fromIdx + toIndexOrDelta.delta
      : currentNames.indexOf(toIndexOrDelta.targetName)
  const reordered = reorderListItem(currentNames, fromIdx, toIdx)
  const nextGroups = groups.map((g, i) => (i === gIdx ? { ...g, comboNames: reordered } : g))
  return { comboGroups: nextGroups, comboUngroupedOrder: ungroupedOrder }
}

export function assignCombosToGroup(
  groups: ComboGroup[],
  ungroupedOrder: string[],
  comboNames: string[],
  targetSlug: string
): { comboGroups: ComboGroup[]; comboUngroupedOrder: string[] } {
  const moving = new Set(comboNames.filter(Boolean))
  if (moving.size === 0) return { comboGroups: groups, comboUngroupedOrder: ungroupedOrder }

  const strippedGroups = groups.map((g) => ({
    ...g,
    comboNames: (g.comboNames || []).filter((name) => !moving.has(name)),
  }))
  let nextUngrouped = ungroupedOrder.filter((name) => !moving.has(name))

  if (targetSlug === UNGROUPED_GROUP_SLUG) {
    nextUngrouped = [...nextUngrouped, ...comboNames.filter((n) => moving.has(n))]
    return { comboGroups: strippedGroups, comboUngroupedOrder: nextUngrouped }
  }

  const nextGroups = strippedGroups.map((g) => {
    if (g.slug !== targetSlug) return g
    const existing = new Set(g.comboNames)
    const additions = comboNames.filter((n) => moving.has(n) && !existing.has(n))
    return { ...g, comboNames: [...g.comboNames, ...additions] }
  })
  return { comboGroups: nextGroups, comboUngroupedOrder: nextUngrouped }
}

export function renameComboInGroups(
  groups: ComboGroup[],
  ungroupedOrder: string[],
  oldName: string,
  newName: string
): { comboGroups: ComboGroup[]; comboUngroupedOrder: string[] } {
  if (!oldName || !newName || oldName === newName) {
    return { comboGroups: groups, comboUngroupedOrder: ungroupedOrder }
  }
  return {
    comboGroups: groups.map((g) => ({
      ...g,
      comboNames: (g.comboNames || []).map((n) => (n === oldName ? newName : n)),
    })),
    comboUngroupedOrder: ungroupedOrder.map((n) => (n === oldName ? newName : n)),
  }
}

export function removeCombosFromGroups(
  groups: ComboGroup[],
  ungroupedOrder: string[],
  deletedNames: string[]
): { comboGroups: ComboGroup[]; comboUngroupedOrder: string[] } {
  const gone = new Set(deletedNames)
  if (gone.size === 0) return { comboGroups: groups, comboUngroupedOrder: ungroupedOrder }
  return {
    comboGroups: groups.map((g) => ({
      ...g,
      comboNames: (g.comboNames || []).filter((n) => !gone.has(n)),
    })),
    comboUngroupedOrder: ungroupedOrder.filter((n) => !gone.has(n)),
  }
}
