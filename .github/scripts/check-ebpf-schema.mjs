import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

export function checkEbpfSchema(schema) {
  const definitions = schema.$defs
  const branches = definitions?.Inbound?.oneOf?.filter(branch => branch.properties?.type?.const === 'ebpf') ?? []
  assert.equal(branches.length, 1, 'Inbound 必须且只能包含一个 eBPF 分支')
  const inbound = branches[0].properties
  assert.equal(Object.hasOwn(inbound, 'mode'), false, 'eBPF 不再使用 mode')
  for (const key of ['tag', 'network', 'udp_timeout', 'tc_priority', 'local', 'shared']) {
    assert.ok(inbound[key], 'eBPF 缺少字段: ' + key)
  }
  for (const [field, name, required] of [
    ['local', 'EBPFLocalOptions', [
      'enabled', 'data_plane', 'cgroup_path', 'dns_mode', 'ipv6', 'bypass_private_address',
      'bypass_port', 'bypass_port_range', 'bypass_rule_set', 'bypass_exclude',
      'include_uid', 'include_uid_range', 'exclude_uid', 'exclude_uid_range',
      'include_android_user', 'include_package', 'exclude_package',
    ]],
    ['shared', 'EBPFSharedOptions', [
      'enabled', 'default_interface', 'data_plane', 'interface', 'dns_mode', 'ipv6', 'bypass_private_address',
      'bypass_port', 'bypass_port_range', 'bypass_rule_set', 'bypass_exclude',
      'include_source_cidr', 'exclude_source_cidr', 'include_mac_address', 'exclude_mac_address',
    ]],
  ]) {
    assert.equal(inbound[field]?.$ref, '#/$defs/' + name, 'eBPF 分支引用错误: ' + field)
    const properties = definitions[name]?.properties
    for (const key of required) {
      assert.ok(properties?.[key], name + ' 缺少字段: ' + key)
    }
    assert.equal(properties.enabled.type, 'boolean', name + ' enabled 必须是布尔值')
    assert.deepEqual([...properties.data_plane.enum].sort(),
      (field === 'local' ? ['cgroup', 'socket_assign'] : ['packet_rewrite', 'socket_assign']), name + ' 数据平面不匹配')
    assert.deepEqual([...properties.dns_mode.enum].sort(), ['hijack', 'off', 'respect_policy'], name + ' DNS 模式不匹配')
  }
  assert.equal(definitions.EBPFSharedOptions.properties.default_interface.type, 'boolean', 'shared default_interface 必须是布尔值')
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  checkEbpfSchema(JSON.parse(readFileSync(process.argv[2], 'utf8')))
}
