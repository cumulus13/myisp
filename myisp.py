#!/usr/bin/env python3
# File: ../../TOOLS/pyx/myisp.py
# Author: Hadi Cahyadi <cumulus13@gmail.com>
# Date: 2025-10-30
# Description: Fetch current ISP info and send Growl notification
# License: MIT

from ctraceback import CTraceback
import os, sys, time, argparse, gc
sys.excepthook = CTraceback()
import requests
from rich import print
from rich.console import Console
from gntplib import Publisher
from progress_session import ProgressSession

console = Console()
try:
    from licface import CustomRichHelpFormatter
except ImportError:
    CustomRichHelpFormatter = argparse.RawTextHelpFormatter


def main():
    """Fetch IP info and send Growl notification"""
    try:
        session = ProgressSession()
        r = session.get("https://ipinfo.io/json")
        if not (r and hasattr(r, "json") and r.status_code < 300):
            console.print("[red]❌ Failed to fetch IP info[/]")
            return

        data = r.json()
        icon = os.path.join(os.path.dirname(__file__), "myisp.png")
        publisher = Publisher("MyISP", ["info"], icon=icon if os.path.isfile(icon) else None)

        try:
            publisher.register()
        except Exception:
            pass

        ip_info = {
            "IP Address": data.get("ip", "N/A"),
            "City": data.get("city", "N/A"),
            "Region": data.get("region", "N/A"),
            "Country": data.get("country", "N/A"),
            "Location": data.get("loc", "N/A"),
            "ISP": data.get("org", "N/A"),
            "Postal Code": data.get("postal", "N/A"),
            "Timezone": data.get("timezone", "N/A"),
        }

        message = ""
        for key, value in ip_info.items():
            message += f"{key}: {value}\n"
            if key == "ISP":
                value = f"[white on #550000]{value}[/]"
            print(f"{key}: {value}")

        try:
            publisher.publish("info", "MyISP", message, icon=icon if os.path.isfile(icon) else None)
        except Exception as e:
            console.print(f"[white on red]ERROR[/] [#FFFF00]send notification[/]: [white on blue]{e}[/]")
            CTraceback(*sys.exc_info())

    finally:
        # Explicit cleanup (for safety in long runs)
        del r, session
        gc.collect()


def usage():
    parser = argparse.ArgumentParser(formatter_class=CustomRichHelpFormatter, prog="myisp")
    parser.add_argument("-m", "--monitor", type=int, help="Monitor mode (interval in seconds)")

    if len(sys.argv) == 1:
        parser.print_help()
        main()
        sys.exit()
        
    args = parser.parse_args()

    if not args.monitor:
        main()
        return

    try:
        while True:
            main()
            print("-" * os.get_terminal_size()[0])
            time.sleep(args.monitor)
            gc.collect()  # manual cleanup every loop
    except KeyboardInterrupt:
        console.print("[yellow]🛑 Monitor stopped by user[/]")
        sys.exit(0)


if __name__ == "__main__":
    usage()
