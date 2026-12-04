import { describe, expect, it } from 'bun:test'
import type { Combo, ComboGroup } from '../../api/client'
import {
  ALL_COMBOS_GROUP_SLUG,
  UNGROUPED_GROUP_SLUG,
  assignCombosToGroup,
  buildComboGroupBuckets,
  moveComboInBucket,
  moveGroup,
  moveGroupToIndex,
  removeCombosFromGroups,
  renameComboInGroups,
  slugifyGroupName,
} from './groups'

function makeCombo(name: string): Combo {
  return {
    id: `id-${name}`,
    name,
    kind: 'llm',
    models: '["openai/gpt-4o"]',
    strategy: 'fallback',
    createdAt: '',
    updatedAt: '',
  }
}

describe('combo groups helpers', () => {
  it('slugifies group names uniquely and avoids reserved slugs', () => {
    expect(slugifyGroupName('Coding Stuff!')).toBe('coding-stuff')
    expect(slugifyGroupName('Coding Stuff', ['coding-stuff'])).toBe('coding-stuff-2')
    expect(slugifyGroupName('All')).toBe('group')
    expect(slugifyGroupName('Ungrouped', ['group'])).toBe('group-2')
    expect(slugifyGroupName('Coding', ['coding'], 'coding')).toBe('coding')
  })

  it('partitions combos by group order, comboNames order, and ungrouped order', () => {
    const combos = [makeCombo('c1'), makeCombo('c2'), makeCombo('c3'), makeCombo('c4')]
    const groups: ComboGroup[] = [
      { slug: 'prod', name: 'Production', comboNames: ['c3', 'missing', 'c1'] },
      { slug: 'coding', name: 'Coding', comboNames: ['c1'] }, // c1 already claimed by prod
    ]

    const res = buildComboGroupBuckets(combos, groups, ['c4', 'c2'])
    expect(res.customGroups.map((g) => g.slug)).toEqual(['prod', 'coding'])
    expect(res.customGroups[0].combos.map((c) => c.name)).toEqual(['c3', 'c1'])
    expect(res.customGroups[1].combos.map((c) => c.name)).toEqual([])
    expect(res.ungrouped.slug).toBe(UNGROUPED_GROUP_SLUG)
    expect(res.ungrouped.combos.map((c) => c.name)).toEqual(['c4', 'c2'])
    expect(res.all.slug).toBe(ALL_COMBOS_GROUP_SLUG)
    expect(res.all.combos.map((c) => c.name)).toEqual(['c3', 'c1', 'c4', 'c2'])
  })

  it('reorders groups by delta or drag target', () => {
    const groups: ComboGroup[] = [
      { slug: 'a', name: 'A', comboNames: [] },
      { slug: 'b', name: 'B', comboNames: [] },
      { slug: 'c', name: 'C', comboNames: [] },
    ]
    expect(moveGroup(groups, 'b', -1).map((g) => g.slug)).toEqual(['b', 'a', 'c'])
    expect(moveGroup(groups, 'a', -1).map((g) => g.slug)).toEqual(['a', 'b', 'c'])
    expect(moveGroupToIndex(groups, 'a', 'c').map((g) => g.slug)).toEqual(['b', 'c', 'a'])
  })

  it('reorders combos inside custom groups and ungrouped bucket', () => {
    const combos = [makeCombo('a'), makeCombo('b'), makeCombo('c'), makeCombo('u1'), makeCombo('u2')]
    const groups: ComboGroup[] = [{ slug: 'coding', name: 'Coding', comboNames: ['a', 'b', 'c'] }]

    const step1 = moveComboInBucket(groups, ['u1', 'u2'], combos, 'coding', 'c', { delta: -1 })
    expect(step1.comboGroups[0].comboNames).toEqual(['a', 'c', 'b'])

    const step2 = moveComboInBucket(step1.comboGroups, step1.comboUngroupedOrder, combos, 'coding', 'b', {
      targetName: 'a',
    })
    expect(step2.comboGroups[0].comboNames).toEqual(['b', 'a', 'c'])

    const step3 = moveComboInBucket(
      step2.comboGroups,
      step2.comboUngroupedOrder,
      combos,
      UNGROUPED_GROUP_SLUG,
      'u2',
      { delta: -1 }
    )
    expect(step3.comboUngroupedOrder).toEqual(['u2', 'u1'])
  })

  it('assigns combos across groups, ungrouped, rename, and delete cleanly', () => {
    const groups: ComboGroup[] = [
      { slug: 'g1', name: 'G1', comboNames: ['c1', 'c2'] },
      { slug: 'g2', name: 'G2', comboNames: ['c3'] },
    ]
    const moved = assignCombosToGroup(groups, ['u1'], ['c1', 'u1'], 'g2')
    expect(moved.comboGroups[0].comboNames).toEqual(['c2'])
    expect(moved.comboGroups[1].comboNames).toEqual(['c3', 'c1', 'u1'])
    expect(moved.comboUngroupedOrder).toEqual([])

    const ungrouped = assignCombosToGroup(moved.comboGroups, moved.comboUngroupedOrder, ['c1'], UNGROUPED_GROUP_SLUG)
    expect(ungrouped.comboGroups[1].comboNames).toEqual(['c3', 'u1'])
    expect(ungrouped.comboUngroupedOrder).toEqual(['c1'])

    const renamed = renameComboInGroups(ungrouped.comboGroups, ungrouped.comboUngroupedOrder, 'c3', 'c3-new')
    expect(renamed.comboGroups[1].comboNames).toEqual(['c3-new', 'u1'])

    const removed = removeCombosFromGroups(renamed.comboGroups, renamed.comboUngroupedOrder, ['u1', 'c1'])
    expect(removed.comboGroups[1].comboNames).toEqual(['c3-new'])
    expect(removed.comboUngroupedOrder).toEqual([])
  })
})
