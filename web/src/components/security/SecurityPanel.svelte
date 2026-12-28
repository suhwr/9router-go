<script lang="ts">
  import TabBar from '../../lib/ui/TabBar.svelte'
  import SecurityAudit from './SecurityAudit.svelte'
  import SecurityGuardrails from './SecurityGuardrails.svelte'
  import SecuritySignIn from './SecuritySignIn.svelte'
  import SecurityTraffic from './SecurityTraffic.svelte'
  import SecurityVault from './SecurityVault.svelte'
  import { SECURITY_TABS, securityTabFromHash } from './securityTabs'

  let activeTab = $state(securityTabFromHash(window.location.hash))
</script>

<div class="flex flex-col gap-5">
  <TabBar tabs={SECURITY_TABS} active={activeTab} label="Security sections" onselect={(tab) => (activeTab = tab)} />

  {#if activeTab === 'sign-in'}
    <SecuritySignIn />
  {:else if activeTab === 'traffic'}
    <SecurityTraffic />
  {:else if activeTab === 'guardrails'}
    <SecurityGuardrails />
  {:else if activeTab === 'audit'}
    <SecurityAudit />
  {:else}
    <SecurityVault />
  {/if}
</div>
