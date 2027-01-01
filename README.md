# Mok Recovery 0.1.1

Windows 10/11 x64용 **읽기 전용 NTFS 복구 도우미**. 잘못 Windows를 설치하고 파티션을 삭제한 데이터 HDD에서, 덮어쓰이지 않은 파일을 찾아 다른 SSD/HDD로 내보내는 도구다. 데이터 복구율은 보장하지 않는다. 원본 파티션 테이블 복구·수정, CHKDSK, 포맷, 초기화 기능은 의도적으로 없다.

## 먼저 주의할 점
- 복구 대상 HDD를 초기화/포맷/파티션 생성/드라이브 문자 지정/CHKDSK하지 않는다.
- 프로그램과 복구 대상이 아닌 출력 폴더는 **서로 다른 물리 디스크**에 둔다. 실행 파일은 Windows가 설치된 정상 SSD에 저장한다.
- 설치가 끝난 후 디스크를 정확히 식별하고, 정상 SSD에 `C:\Recovery` 등의 폴더를 미리 만든다.
- 디스크에서 클릭 소리·읽기 오류·연결 해제가 발생하면 반복 스캔하지 말고 전문 복구를 고려한다.
- 중요한 자료라면 충분한 별도 저장 공간에 전체 이미지를 먼저 만들고 그 이미지로 복구한다. 직접 읽기 복구는 시간/공간 절약이 필요한 정상 HDD에서 선택한다.
- 암호화된 BitLocker 볼륨, 심하게 깨진 NTFS MFT, 이미 덮어쓴 데이터, 덮어쓴 파일명은 복구할 수 없을 수 있다. 파일 실행·매크로 실행은 하지 말고 검사부터 한다.

## 가장 간편한 사용 방법
1. **다른 정상 SSD에 릴리즈의 단일 EXE를 저장**한다. 외부 압축 해제 또는 별도 설치가 필요 없다. 복구 엔진은 검증된 출력 폴더에만 자동 추출된다.
2. MokRecovery.exe 우클릭 → **관리자 권한으로 실행**한다. 디스크 번호는 Windows 재설치 전후 바뀔 수 있으므로 이번에 표시된 모델명과 용량을 확인한다.
3. 잃어버린 HDD 번호를 입력하고 재확인, C:\Recovery처럼 다른 물리 디스크에 있는 기존 폴더를 지정한다.
4. **Quick scan (1)**: 앞뒤 128MiB(작은 디스크는 전체)에서 NTFS 부트 레코드 후보를 검사한다.
5. 후보의 Offset(섹터 단위)을 기록. 예전 대용량 NTFS 볼륨과 크기가 맞는 후보를 선택한다. 새로 설치했던 Windows의 작은 파티션과 혼동하지 않는다. **후보는 추정치이며 복구 성공의 증거가 아니다.**
6. **Project/Codex priority recovery (3)**: 검증 가능한 NTFS 후보에서 Codex/Projects/GitHub/.git 경로의 코드/문서 파일을 빠르게 추출한다. `priority-map.csv`에서 원본 경로와 추출 파일을 교차 확인한다. 첫 검색에서 후보가 없으면 **Deep scan (2)**.
7. **Extract all available files (4)**: 해당 후보에서 할당 및 삭제 파일을 추출한다. **Full disk image (5)**: 전체 디스크가 들어갈 여유 공간이 있을 때만 실행한다.
8. 결과는 매 실행별 새 케이스 폴더로 나뉜다. 덤프 파일과 실제 추출 파일을 혼동하지 않는다.

### CLI 예시 (관리자 PowerShell, 대상 HDD 번호가 2라고 가정)
```powershell
.\MokRecovery.exe list
.\MokRecovery.exe quick --disk 2 --confirm 2 --dest C:\Recovery
.\MokRecovery.exe priority --disk 2 --confirm 2 --dest C:\Recovery --offset 2048
.\MokRecovery.exe recover --disk 2 --confirm 2 --dest C:\Recovery --offset 2048 --mode all
.\MokRecovery.exe dump --disk 2 --confirm 2 --dest E:\Recovery
```
**예시 번호, 오프셋, 드라이브 문자는 그대로 사용하면 안 된다. 반드시 각 환경에서 확인한 실제 값을 입력한다.** 출력 디스크는 원본 HDD와 물리적으로 달라야 한다.

전체 이미지가 완료되었다면 원본에 재접근하지 않고:
```powershell
.\MokRecovery.exe deep --image E:\Recovery\CASE\dumps\disk.img --sector 512 --dest C:\Recovery
.\MokRecovery.exe priority --image E:\Recovery\CASE\dumps\disk.img --sector 512 --offset 2048 --dest C:\Recovery
```
4Kn 디스크는 원본 sector size에 맞춰 `--sector 4096`을 사용한다.

## 파이프라인/안전
- PowerShell Get-Disk로 물리 디스크 목록, 모델, 용량, 식별자, 논리 섹터 크기를 조회. 현재 부팅/시스템 디스크를 차단.
- 출력 폴더는 현재 조회 가능한 다른 물리 디스크의 기존 폴더로 제한. 재분석 지점, 물리적 매핑이 불명확한 RAID/Storage Spaces, 네트워크 경로는 직접 물리 HDD 작업에서 거부한다.
- 원본은 Go의 읽기 전용 핸들로 읽으며, 8MiB 재사용 버퍼 / 섹터 정렬된 순차 읽기. 실패하면 즉시 중단. 빠른 탐색은 전체 디스크를 읽지 않음; 전체 탐색은 더 오래 걸림.
- NTFS 시그니처+BPB+MFT 위치+볼륨 길이 검사를 통과한 부트 레코드만 추정 후보로 표시. 백업 부트 레코드에서 역산한 오프셋도 별도 표시. 추정값은 TSK fsstat으로 확인. 새 Windows가 옛 NTFS MFT를 덮었으면 fsstat 성공이라도 옛 파일을 찾지 못할 수 있다.
- 공식 The Sleuth Kit의 `fsstat`, `fls`, `icat`, `tsk_recover` 사용. 원본에 파티션 변경을 요청하지 않는다. 고장 징후 시 중지.
- 우선 모드는 파일 이름·메타데이터를 검색하여 한 HDD에 경쟁 I/O를 난발하지 않고 필요한 파일만 추출. node_modules 및 일반 Windows 폴더 제외. 안전한 생성 파일명과 원본 경로 매핑 제공. 한 케이스당 최대 20,000개; 신규 전체 복구 모드는 별도.
- 전체 이미지 생성 중 SHA-256을 동시에 계산. 읽기 실패/중단 시 .partial만 남기고 완전한 이미지라고 표시하지 않는다. 이미지는 원본 크기만큼의 공간이 필요하며 NTFS/exFAT/ReFS만 허용한다. 원본의 불량 섹터를 건너뛰는 전문 이미저가 아니다.
- `reports/recovered-inventory.csv`는 종류/크기/추출 상태를 기록. ZIP/Office/JSON의 구조와 일부 미디어 매직 바이트 점검은 무결성 보증이 아니며, 모든 데이터는 개별 확인 필요.
- 자동화된 실제 디스크 테스트는 **미실시**. Linux 합성 raw image의 스캔/덤프/해시 보존과 모의 TSK 엔진 우선 복구, 오류 처리 테스트 7개(내장 엔진 추출 검증 포함). Windows x64 교차 빌드 성공. 사용자 HDD를 검사하거나 변경한 적 없다.
- 디스크 변경/케이블 분리/핫플러그 중에는 프로그램을 사용하지 말 것.

## 출력 구조
```
mok-recovery-날짜-임의ID/
  dumps/disk.img             # 원본 디스크 이미지 (복구 완료 파일이 아님)
  dumps/disk.img.partial     # 실패/미완료 이미지인 경우
  recovered/                 # 실제 추출된 데이터 (원본과 비교/검증 필요)
  reports/source.json
  reports/ntfs-candidates.json
  reports/fsstat.txt
  reports/metadata-list.txt
  reports/priority-map.csv
  reports/recovered-inventory.csv
  reports/dump.json
```

## 외부 복구 엔진
- TSK 4.15.0 공식 [Windows 바이너리](https://github.com/sleuthkit/sleuthkit/releases/download/sleuthkit-4.15.0/sleuthkit-4.15.0-win32.zip)
- SHA-256: `c2ebab8105b893d97bd8ce35b88e01985e2a106efc97f03adf95840a631b20ce` (공식 GitHub release asset digest 대조).
- 엔진 원본 [소스 및 라이선스](https://github.com/sleuthkit/sleuthkit/tree/sleuthkit-4.15.0), 배포 시 포함된 원본 라이선스를 유지.
- [TSK recover manual](https://www.sleuthkit.org/sleuthkit/man/tsk_recover.html) · [TestDisk partition recovery](https://www.cgsecurity.org/testdisk_doc/partition_recovery.html). MFT가 손상된 경우, 복제 이미지에 TestDisk/PhotoRec 또는 전문 복구를 사용. PhotoRec은 원본 파일명과 폴더 구조가 보존되지 않을 수 있다.

## 빌드
```
bash build.sh
```
Go 표준 라이브러리만 사용. 공식 엔진 아카이브를 SHA-256으로 검증하고 실행 파일에 내장한다.
