#!/usr/bin/env python3
"""Exercise DonationToken and Crowdfund nested calls on the localnet VM."""
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

ENGINE = os.environ.get("KOTTG_E2E_ENGINE", "http://localhost:8084")
BIN_DIR = os.environ.get("KOTTG_E2E_BIN_DIR", "contracts")
KSEL_BIN = os.environ.get("KOTTG_KSEL_BIN", "/tmp/kselbin")
G = "0x66d1acb3f9065eabecd97b0c2df07de45245518f"
ALICE = "0xb01769d48d9ab0ab0029ce9b78e1de769cba11fd"
BOB = "0xc14e6d866bac49aaf92694a962d1a0a533475794"


def selector(signature):
    result = subprocess.run([KSEL_BIN, signature], check=True, capture_output=True, text=True)
    return result.stdout.split()[1]


def identity(address):
    result = subprocess.run([KSEL_BIN, address], check=True, capture_output=True, text=True)
    return int(result.stdout.split()[-1], 16)


def word(value):
    return format(int(value, 16) if isinstance(value, str) else value, "064x")


def request(path, payload):
    req = urllib.request.Request(ENGINE + path, data=json.dumps(payload).encode(),
                                 headers={"Content-Type": "application/json"})
    try:
        return json.load(urllib.request.urlopen(req, timeout=60))
    except urllib.error.HTTPError as error:
        return json.loads(error.read().decode())


def deploy(name):
    with open(os.path.join(BIN_DIR, name + ".bin"), "rb") as bytecode:
        code = bytecode.read().hex()
    result = request("/api/contract/deploy", {
        "creator": G, "bytecode": code, "name": "Kottg" + name,
        "version": "localnet-e2e", "gasLimit": 8000000,
    })
    address = (result.get("contract") or {}).get("address")
    if not address:
        raise RuntimeError("deploy " + name + " failed: " + json.dumps(result, sort_keys=True))
    return address


def call(address, signature, caller, *args):
    calldata = selector(signature) + "00" * 28 + "".join(word(arg) for arg in args)
    result = request("/api/contract/call", {
        "contract_address": address, "caller": caller, "input": calldata,
        "gas_limit": 8000000, "gas_price": 1000000000,
    })
    execution = result.get("execution", {})
    return execution.get("success", False), execution.get("return_data", "0x"), execution


def value(return_data):
    if len(return_data) < 66:
        return None
    return int(return_data[2:66], 16)


def expect(description, condition, detail=""):
    if not condition:
        raise AssertionError(description + (": " + detail if detail else ""))
    print("PASS " + description)


def main():
    owner_id, alice_id, bob_id = identity(G), identity(ALICE), identity(BOB)
    token = deploy("DonationToken")
    ok, _, execution = call(token, "init(address)", G, owner_id)
    expect("DonationToken init", ok, json.dumps(execution))
    ok, _, execution = call(token, "mint(address,u256)", G, alice_id, 100)
    expect("DonationToken minter mint", ok, json.dumps(execution))
    ok, _, _ = call(token, "mint(address,u256)", ALICE, bob_id, 1)
    expect("DonationToken rejects non-minter mint", not ok)

    campaign = deploy("Crowdfund")
    campaign_id = identity(campaign)
    deadline = int(time.time()) + 600
    ok, _, execution = call(campaign, "init(address,address,u256,u256)", G,
                            token, bob_id, 10, deadline)
    expect("Crowdfund init", ok, json.dumps(execution))

    ok, _, execution = call(campaign, "donate(u256)", ALICE, 10)
    expect("unapproved nested transferFrom reverts", not ok, json.dumps(execution))
    ok, raised, _ = call(campaign, "getRaised()", ALICE)
    ok2, donation, _ = call(campaign, "myDonation()", ALICE)
    ok3, alice_balance, _ = call(token, "balanceOf(address)", ALICE, alice_id)
    ok4, campaign_balance, _ = call(token, "balanceOf(address)", ALICE, campaign_id)
    expect("failed donation rolls back parent and token state",
           ok and ok2 and ok3 and ok4 and value(raised) == 0 and value(donation) == 0
           and value(alice_balance) == 100 and value(campaign_balance) == 0)

    ok, _, execution = call(token, "approve(address,u256)", ALICE, campaign_id, 10)
    expect("approve campaign allowance", ok, json.dumps(execution))
    ok, result, execution = call(campaign, "donate(u256)", ALICE, 10)
    expect("donation executes nested token transferFrom", ok and value(result) == 1, json.dumps(execution))
    ok, raised, _ = call(campaign, "getRaised()", BOB)
    ok2, donation, _ = call(campaign, "myDonation()", ALICE)
    ok3, alice_balance, _ = call(token, "balanceOf(address)", ALICE, alice_id)
    ok4, campaign_balance, _ = call(token, "balanceOf(address)", ALICE, campaign_id)
    expect("donation, allowance pull and parent storage persist atomically",
           ok and ok2 and ok3 and ok4 and value(raised) == 10 and value(donation) == 10
           and value(alice_balance) == 90 and value(campaign_balance) == 10)

    ok, result, execution = call(campaign, "payout()", ALICE)
    expect("payout executes nested token transfer", ok and value(result) == 1, json.dumps(execution))
    ok, settled, _ = call(campaign, "getSettled()", BOB)
    ok2, beneficiary_balance, _ = call(token, "balanceOf(address)", BOB, bob_id)
    ok3, campaign_balance, _ = call(token, "balanceOf(address)", BOB, campaign_id)
    expect("payout settles and conserves token balances",
           ok and ok2 and ok3 and value(settled) == 1 and value(beneficiary_balance) == 10
           and value(campaign_balance) == 0)
    ok, _, execution = call(campaign, "payout()", ALICE)
    expect("second payout reverts after settlement", not ok, json.dumps(execution))
    print("===== GATE 7 (Crowdfund/DonationToken): 11 passed / 0 failed =====")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("FAIL GATE 7:", error, file=sys.stderr)
        sys.exit(1)
