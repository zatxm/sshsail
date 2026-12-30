# This script runs in a private, non-interactive channel. Its input only
# selects which read-only collectors to run for the next snapshot.
export LC_ALL=C
if [ ! -r /proc/stat ] || [ ! -r /proc/meminfo ] || [ ! -r /proc/uptime ] ||
   ! command -v awk >/dev/null 2>&1 || [ "$(uname -s 2>/dev/null)" != Linux ]; then
    printf '=unsupported\n'
    exit 0
fi

collect_hardware() {
    printf '=hardware\n'
    awk -F: '
        $1 ~ /^(model name|Processor|cpu|uarch)[[:space:]]*$/ {
            sub(/^[^:]*:[[:space:]]*/, "")
            if (length($0)) {printf "processor\t%s\n",$0; exit}
        }
    ' /proc/cpuinfo 2>/dev/null
    printf 'arch\t%s\n' "$(uname -m 2>/dev/null)"
    model=
    if [ -r /sys/class/dmi/id/product_name ]; then
        IFS= read -r model < /sys/class/dmi/id/product_name
        if [ -r /sys/class/dmi/id/sys_vendor ]; then
            IFS= read -r vendor < /sys/class/dmi/id/sys_vendor
            printf 'vendor\t%s\n' "$vendor"
        fi
    elif [ -r /sys/firmware/devicetree/base/model ]; then
        model=$(tr -d '\000' < /sys/firmware/devicetree/base/model)
    fi
    printf 'model\t%s\n' "$model"
    for block in /sys/block/*; do
        # Whole disks have a device link. Partitions, loop devices and
        # device-mapper volumes must not add to the hardware capacity.
        [ -e "$block/device" ] && [ -r "$block/size" ] || continue
        IFS= read -r sectors < "$block/size"
        printf 'disk-sectors\t%s\n' "$sectors"
    done

    printf '=gpu\n'
    for card in /sys/class/drm/card[0-9]*; do
        case "${card##*/}" in *-*) continue ;; esac
        [ -d "$card/device" ] || continue
        label=
        if [ -r "$card/device/uevent" ] && command -v lspci >/dev/null 2>&1; then
            slot=
            while IFS='=' read -r key value; do
                if [ "$key" = PCI_SLOT_NAME ]; then
                    slot=$value
                    break
                fi
            done < "$card/device/uevent"
            if [ -n "$slot" ]; then
                label=$(lspci -D -s "$slot" -vmm 2>/dev/null |
                    awk '/^Device:/ {sub(/^Device:[[:space:]]*/,""); print; exit}')
            fi
        fi
        if [ -z "$label" ] && [ -r "$card/device/vendor" ] && [ -r "$card/device/device" ]; then
            IFS= read -r vendor < "$card/device/vendor"
            IFS= read -r device < "$card/device/device"
            label="${card##*/} $vendor $device"
        fi
        [ -n "$label" ] && printf '%s\n' "$label"
    done
}

while IFS= read -r request; do
    printf '=basic\n'
    set -- /proc/stat /proc/meminfo /proc/uptime
    case "$request" in
        *p*) ;;
        *) set -- "$@" /proc/net/dev /proc/loadavg ;;
    esac
    awk '
        FILENAME=="/proc/stat" && $1 ~ /^cpu[0-9]*$/ {print}
        FILENAME=="/proc/meminfo" && $1 ~ /^(MemTotal|MemAvailable|MemFree|Buffers|Cached|SReclaimable):$/ {print}
        FILENAME=="/proc/net/dev" && NF>=17 {print "net", $1, $2, $10}
        FILENAME=="/proc/loadavg" {print "load", $1, $2, $3}
        FILENAME=="/proc/uptime" {print "uptime", $1}
    ' "$@" 2>/dev/null
    case "$request" in *r*)
        printf '=diskio\n'
        if [ -r /proc/diskstats ]; then
            awk 'NF>=10 {print $1 ":" $2, $6, $10}' /proc/diskstats
        fi
        ;;
    esac
    case "$request" in *d*)
        printf '=disk\n'
        df -alPk 2>/dev/null
        printf '=mounts\n'
        cat /proc/self/mountinfo 2>/dev/null
        ;;
    esac
    case "$request" in *b*)
        printf '=parents\n'
        for disk in /sys/block/*; do
            [ -r "$disk/dev" ] && IFS= read -r id < "$disk/dev" || continue
            for partition in "$disk"/*/partition; do
                [ -r "$partition" ] && IFS= read -r part < "${partition%/*}/dev" || continue
                printf '%s %s\n' "$part" "$id"
            done
            # Only assign a mapped volume to a single unambiguous backing device.
            set -- "$disk"/slaves/*/dev
            if [ "$#" = 1 ] && [ -r "$1" ] && IFS= read -r backing < "$1"; then
                printf '%s %s\n' "$id" "$backing"
            fi
        done 2>/dev/null
        ;;
    esac
    case "$request" in *p*)
        printf '=processes\n'
        # Pass file names through a pipe to avoid exceeding the argument limit
        # on busy hosts. Cap the sample before sending it over SSH.
        awk '
            BEGIN {
                count=0
                while (("printf \"%s\\n\" /proc/[0-9]*/stat" | getline file)>0) {
                    if (count>=8192) {print "!"; break}
                    if ((getline line < file)>0) {
                        # A process name can contain characters that break a
                        # line, including newline. Skip incomplete records.
                        if (match(line, /^[0-9]+ \(.*\) [A-Za-z] /)) {
                            start=index(line,"(")
                            if (split(substr(line,RLENGTH+1),f,/ +/)>=21) {
                                printf "%s %s %s %s %s %s\n", substr(line,1,start-2),f[11],f[12],f[19],f[21],substr(line,start+1,RLENGTH-start-4)
                                count++
                            }
                        }
                    }
                    close(file)
                }
            }
        ' 2>/dev/null
        ;;
    esac
    case "$request" in *i*)
        printf '=addresses\n'
        if command -v ip >/dev/null 2>&1; then ip -o addr show 2>/dev/null; fi
        ;;
    esac
    case "$request" in *n*)
        printf '=listeners\n'
        if command -v ss >/dev/null 2>&1; then
            if ss -H -lntu -p 2>/dev/null; then printf '!ok\n'; fi
        fi
        ;;
    esac
    case "$request" in *u*)
        printf '=users\n'
        if command -v who >/dev/null 2>&1; then who 2>/dev/null; fi
        ;;
    esac
    case "$request" in *h*)
        printf '=system\n'
        uname -r 2>/dev/null
        id -un 2>/dev/null
        getconf PAGESIZE 2>/dev/null || printf '4096\n'
        awk -F= '$1=="PRETTY_NAME" {sub(/^[^=]*=/,""); print; exit}' /etc/os-release 2>/dev/null
        ;;
    esac
    case "$request" in *w*) collect_hardware ;; esac
    printf '=end\n'
done
