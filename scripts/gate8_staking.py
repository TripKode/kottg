#!/usr/bin/env python3
"""Exercise StakingQuery precompiles and policy boundaries on localnet."""
import json
import os
import subprocess
import sys
import urllib.error
import urllib.request

ENGINE = os.environ.get("KOTTG_E2E_ENGINE", "http://localhost:8084")
BIN_DIR = os.environ.get("KOTTG_E2E_BIN_DIR", "contracts")
KSEL_BIN = os.environ.get("KOTTG_KSEL_BIN", "/tmp/kselbin")
VALIDATOR = os.environ.get("KOTTG_E2E_DPOS_VALIDATOR", "0x8450012240974e9230403180de08d05692672b41")
OWNER = "0x66d1acb3f9065eabecd97b0c2df07de45245518f"
OTHER = "0xb01769d48d9ab0ab0029ce9b78e1de769cba11fd"


def selector(signature):
    result = subprocess.run([KSEL_BIN, signature], check=True, capture_output=True, text=True)
    return result.stdout.split()[1]


def identity(address):
    result = subprocess.run([KSEL_BIN, address], check=True, capture_output=True, text=True)
    return int(result.stdout.split()[-1], 16)


def request(path, payload):
    req = urllib.request.Request(ENGINE + path, data=json.dumps(payload).encode(),
                                 headers={"Content-Type": "application/json"})
    try:
        return json.load(urllib.request.urlopen(req, timeout=30))
    except urllib.error.HTTPError as error:
        return json.loads(error.read().decode())


def deploy():
    with open(os.path.join(BIN_DIR, "StakingQuery.bin"), "rb") as bytecode:
        code = bytecode.read().hex()
    result = request("/api/contract/deploy", {
        "creator": OWNER, "bytecode": code, "name": "KottgStakingQuery",
        "version": "localnet-e2e", "gasLimit": 8000000,
    })
    address = (result.get("contract") or {}).get("address")
    if not address:
        raise RuntimeError("StakingQuery deploy failed: " + json.dumps(result, sort_keys=True))
    return address


def call(address, signature, caller, *args):
    calldata = selector(signature) + "00" * 28 + "".join(format(int(arg, 16) if isinstance(arg, str) else arg, "064x") for arg in args)
    req = urllib.request.Request(ENGINE + "/api/contract/call", data=json.dumps({
        "contract_address": address, "caller": caller, "input": calldata,
        "gas_limit": 4000000, "gas_price": 1000000000,
    }).encode(), headers={"Content-Type": "application/json"})
    try:
        result = json.load(urllib.request.urlopen(req, timeout=30))
    except urllib.error.HTTPError as error:
        result = json.loads(error.read().decode())
    execution = result.get("execution", {})
    return execution.get("success", False), execution.get("return_data", "0x"), execution


def value(data):
    return int(data[2:66], 16) if data and len(data) >= 66 else None


def expect(description, condition, detail=""):
    if not condition:
        raise AssertionError(description + (": " + detail if detail else ""))
    print("PASS " + description)


def main():
    address = deploy()
    owner_id = identity(OWNER)
    ok, _, execution = call(address, "init(address,u256)", OWNER, owner_id, 1)
    expect("StakingQuery init", ok, json.dumps(execution))
    ok, owner, _ = call(address, "getOwner()", OTHER)
    expect("view getOwner returns initialized owner", ok and value(owner) == owner_id)
    ok, _, execution = call(address, "setMinStake(u256)", OTHER, 2)
    expect("onlyOwner blocks unauthorized minimum stake update", not ok, json.dumps(execution))
    ok, _, execution = call(address, "setMinStake(u256)", OWNER, 0)
    expect("positive minimum stake guard reverts on zero", not ok, json.dumps(execution))
    ok, _, execution = call(address, "setMinStake(u256)", OWNER, 2)
    expect("owner updates minimum stake", ok, json.dumps(execution))

    ok, stake, execution = call(address, "getValidatorStake(address)", OTHER, VALIDATOR)
    expect("staking precompile getStake executes", ok and value(stake) is not None, json.dumps(execution))
    ok, active, execution = call(address, "isValidatorActive(address)", OTHER, VALIDATOR)
    expect("staking precompile isValidator executes", ok and value(active) in (0, 1), json.dumps(execution))
    ok, queries, _ = call(address, "getQueryCount()", OTHER)
    expect("state writes and event path persist query count", ok and value(queries) == 1)
    print("===== GATE 8 (StakingQuery): 8 passed / 0 failed =====")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("FAIL GATE 8:", error, file=sys.stderr)
        sys.exit(1)
